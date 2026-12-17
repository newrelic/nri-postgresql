package performancemetrics

import (
	"strings"
	"testing"
)

func TestBuildExplainQuery(t *testing.T) {
	tests := []struct {
		name, in, want string
		ok             bool
	}{
		{"simple select", "SELECT 1", "EXPLAIN (FORMAT JSON) SELECT 1", true},
		{"trailing semicolon", "select * from t;  ", "EXPLAIN (FORMAT JSON) select * from t", true},
		{"leading comments", "/* hi */ -- x\n WITH a AS (SELECT 1) SELECT * FROM a", "EXPLAIN (FORMAT JSON) WITH a AS (SELECT 1) SELECT * FROM a", true},
		{"semicolon in string", "SELECT 'a;b'", "EXPLAIN (FORMAT JSON) SELECT 'a;b'", true},
		{"escaped quote in string", "SELECT 'it''s; ok'", "EXPLAIN (FORMAT JSON) SELECT 'it''s; ok'", true},
		{"E string backslash quote", `SELECT E'a\'; b'`, `EXPLAIN (FORMAT JSON) SELECT E'a\'; b'`, true},
		{"quoted identifier", `SELECT "a;b" FROM t`, `EXPLAIN (FORMAT JSON) SELECT "a;b" FROM t`, true},
		{"dollar quote", "SELECT $$a;b$$", "EXPLAIN (FORMAT JSON) SELECT $$a;b$$", true},
		{"tagged dollar quote", "SELECT $t$a;b$t$", "EXPLAIN (FORMAT JSON) SELECT $t$a;b$t$", true},
		{"positional param", "SELECT * FROM t WHERE a = $1; ", "EXPLAIN (FORMAT JSON) SELECT * FROM t WHERE a = $1", true},
		{"tag mismatch is one string", "SELECT $a$ x $b$; DROP TABLE t; $a$", "EXPLAIN (FORMAT JSON) SELECT $a$ x $b$; DROP TABLE t; $a$", true},
		{"dml", "UPDATE t SET a = 1", "EXPLAIN (FORMAT JSON) UPDATE t SET a = 1", true},
		{"semicolon in comment", "SELECT 1 /* ; */", "EXPLAIN (FORMAT JSON) SELECT 1", true},

		{"stacked", "SELECT 1; INSERT INTO exec_log VALUES (1)", "", false},
		{"stacked after comment", "SELECT 1 /* x */; DROP TABLE t", "", false},
		{"stacked after line comment", "SELECT 1;-- c\nDROP TABLE t", "", false},
		{"quote does not hide terminator", "SELECT 'a'; DROP TABLE t; SELECT 'b'", "", false},
		{"E string does not swallow", `SELECT 'a\'; DROP TABLE t; --'`, "", false},
		{"mismatched tag unterminated", "SELECT $a$ x $b$; DROP TABLE t;", "", false},
		{"not explainable", "DROP TABLE t", "", false},
		{"nested explain analyze", "EXPLAIN ANALYZE SELECT 1", "", false},
		{"keyword prefix", "SELECTX 1", "", false},
		{"empty", "  ", "", false},
		{"only comment", "-- SELECT 1", "", false},
		{"unterminated string", "SELECT 'a", "", false},
		{"unterminated comment", "SELECT 1 /* a", "", false},
		{"unterminated dollar", "SELECT $$a", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := buildExplainQuery(tt.in)
			if tt.ok != (err == nil) {
				t.Fatalf("buildExplainQuery(%q) err = %v, want ok=%v", tt.in, err, tt.ok)
			}
			if tt.ok && got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// Each construct hides a ';' that is NOT a statement terminator.
var hidingConstructs = []string{
	`'a;b'`, `'it''s;'`, `E'a\';b'`, `e'\;'`, `"a;b"`, `"a"";b"`, `$$a;b$$`, `$t$a;b$t$`, `$_x1$;$_x1$`,
	`/* ; */`, `/* a /* nested ; */ b ; */`, "-- ;\n", `U&'a;b'`, `B'1;'`, `X'a;'`,
}

// Fires only if the validator mis-tokenizes: a closed construct followed by a real terminator.
func TestBuildExplainQuery_constructsDoNotHideRealTerminator(t *testing.T) {
	payloads := []string{"; INSERT INTO t VALUES (1)", ";INSERT INTO t VALUES (1)", " ;\nDROP TABLE t", ";;SELECT 1", "; -- c\nSELECT 1"}
	for _, c := range hidingConstructs {
		for _, p := range payloads {
			in := "SELECT " + c + " " + p
			if _, err := buildExplainQuery(in); err == nil {
				t.Errorf("stacked statement accepted: %q", in)
			}
		}
	}
}

func TestBuildExplainQuery_constructsHideInnerSemicolon(t *testing.T) {
	for _, c := range hidingConstructs {
		for _, tail := range []string{"", ";", " ; ", " -- done"} {
			in := "SELECT " + c + " AS x" + tail
			got, err := buildExplainQuery(in)
			if err != nil {
				t.Errorf("legitimate single statement rejected: %q: %v", in, err)
				continue
			}
			if want := "EXPLAIN (FORMAT JSON) SELECT " + c + " AS x"; !(got == want || got == want+" -- done" || got == want+" "+strings.TrimSpace(tail)) {
				t.Errorf("unexpected rewrite for %q: %q", in, got)
			}
		}
	}
}

func TestBuildExplainQuery_moreCases(t *testing.T) {
	ok := []string{
		"select", // keyword alone; Postgres will reject it, we only guard stacking
		"SELECT\n1",
		"\t\n SELECT 1",
		"/*+ hint */ SELECT 1",
		"WITH RECURSIVE r AS (SELECT 1) SELECT * FROM r",
		"VALUES (1),(2)",
		"TABLE users",
		"MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN DELETE",
		"UPDATE t SET a = 'x;y' WHERE b = $1",
		"DELETE FROM t WHERE a = $1 AND b = $2",
		"SELECT 1 -- trailing comment ; DROP TABLE t",
		"SELECT 1 /* trailing ; */",
		"SELECT * FROM \"weird;table\"",
		"select 'é;ü'",
		"SELECT 1;",
		"SELECT 1;;;",
		"SELECT 1 ; -- comment only after\n",
		"SELECT 1 ; /* c */ ",
		// Backslashes that do not precede a closing quote are unambiguous.
		`SELECT * FROM t WHERE a LIKE '%\_%'`,
		`SELECT 'a\\' ; `,
		`SELECT 'C:\dir\file'`,
		`SELECT E'a\'b;c'`,
	}
	for _, in := range ok {
		if _, err := buildExplainQuery(in); err != nil {
			t.Errorf("expected accept, got error for %q: %v", in, err)
		}
	}

	bad := []string{
		"", " ", ";", ";;", "-- c", "/* c */", "/* unterminated SELECT 1",
		"SELECT 1; SELECT 2",
		"SELECT 1;SELECT 2",
		"SELECT 1;\nSELECT 2",
		"SELECT 1 ; /* c */ SELECT 2",
		"; SELECT 1",
		"/* c */ ; SELECT 1",
		"SELECT 'a'; SELECT 'b'",
		`SELECT "a"; SELECT "b"`,
		"SELECT $$a$$; SELECT $$b$$",
		"DROP TABLE t", "CREATE TABLE t(a int)", "TRUNCATE t", "ALTER ROLE x SUPERUSER", "COPY t TO PROGRAM 'id'",
		"GRANT ALL ON t TO PUBLIC", "DO $$ BEGIN END $$", "CALL p()", "SET ROLE x", "SHOW ALL", "EXPLAIN SELECT 1",
		"EXPLAIN ANALYZE SELECT 1", "ANALYZE t", "VACUUM", "LISTEN x", "NOTIFY x", "BEGIN", "COMMIT", "PREPARE p AS SELECT 1",
		"EXECUTE p", "SELECTED 1", "SELECT_1", "INSERTS", "WITHIN", "SELECT'a'; DROP TABLE t; --'",
		"SELECT 1 /* a */ ; /* b */ DROP TABLE t",
		"SELECT 'unterminated", `SELECT "unterminated`, "SELECT $$unterminated", "SELECT $tag$unterminated $other$",
		"SELECT E'\\'; DROP TABLE t; --",
		// Ambiguous under standard_conforming_strings on/off: must be refused.
		`SELECT 'a\'' ; DROP T; -- '`,
		`SELECT 'a\' ; DROP T; --'`,
		`SELECT 'a\\\'' ; DROP T; -- '`,
	}
	for _, in := range bad {
		if _, err := buildExplainQuery(in); err == nil {
			t.Errorf("expected reject for %q", in)
		}
	}
}

// Property: whatever is accepted must be wrapped verbatim, begin with the EXPLAIN prefix, and
// be stable when validated again (so output never grows extra statements).
func FuzzBuildExplainQuery(f *testing.F) {
	seeds := []string{"SELECT 1", "SELECT 1; DROP TABLE t", "SELECT 'a;b'", "SELECT $$;$$", "/* x */ select 1 -- y", `SELECT E'\';'`, "WITH a AS (SELECT 1) SELECT 1;"}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out, err := buildExplainQuery(in)
		if err != nil {
			return
		}
		const prefix = "EXPLAIN (FORMAT JSON) "
		if !strings.HasPrefix(out, prefix) {
			t.Fatalf("missing prefix: %q", out)
		}
		body := strings.TrimPrefix(out, prefix)
		if !strings.Contains(in, body) {
			t.Fatalf("body %q not taken verbatim from input %q", body, in)
		}
		again, err := buildExplainQuery(body)
		if err != nil || again != out {
			t.Fatalf("accepted body is not stable: in=%q out=%q again=%q err=%v", in, out, again, err)
		}
	})
}
