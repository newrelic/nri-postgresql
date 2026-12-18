package metrics

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/newrelic/nri-postgresql/src/collection"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// parseSQLLiteral is an independent reference reader for a single PostgreSQL string literal.
// It returns the literal's value and the number of bytes consumed. ok is false if the input does
// not start with a well-formed literal. escapeSyntax selects E” semantics for plain ” literals,
// emulating standard_conforming_strings = off (backslash is an escape character).
func parseSQLLiteral(s string, backslashEscapesInPlain bool) (value string, consumed int, ok bool) {
	i := 0
	escape := backslashEscapesInPlain
	if strings.HasPrefix(s, "E'") {
		escape = true
		i = 1
	}
	if i >= len(s) || s[i] != '\'' {
		return "", 0, false
	}
	i++
	var b strings.Builder
	for i < len(s) {
		switch c := s[i]; {
		case escape && c == '\\':
			if i+1 >= len(s) {
				return "", 0, false
			}
			b.WriteByte(s[i+1])
			i += 2
		case c == '\'':
			if i+1 < len(s) && s[i+1] == '\'' {
				b.WriteByte('\'')
				i += 2
				continue
			}
			return b.String(), i + 1, true
		default:
			b.WriteByte(c)
			i++
		}
	}
	return "", 0, false
}

func Test_QuoteLiteral(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "mydb", `'mydb'`},
		{"empty", "", `''`},
		{"spaces and punctuation", "my db-1.x", `'my db-1.x'`},
		{"dotted", "public.users", `'public.users'`},
		{"unicode", "données_日本", `'données_日本'`},
		{"double quote untouched", `a"b`, `'a"b'`},
		{"percent untouched", "a%DATABASES%b", `'a%DATABASES%b'`},
		{"semicolon untouched inside literal", "a;b", `'a;b'`},
		{"single quote", "o'brien", `'o''brien'`},
		{"only quote", "'", `''''`},
		{"two quotes", "''", `''''''`},
		{"leading quote", "'abc", `'''abc'`},
		{"trailing quote", "abc'", `'abc'''`},
		{"classic break-out", "x'); DROP TABLE t; --", `'x''); DROP TABLE t; --'`},
		{"union break-out", "x') UNION SELECT 1 --", `'x'') UNION SELECT 1 --'`},
		{"backslash", `a\b`, `E'a\\b'`},
		{"backslash before quote", `a\'b`, `E'a\\''b'`},
		{"trailing backslash", `a\`, `E'a\\'`},
		{"quote then backslash", `'\`, `E'''\\'`},
		{"only backslash", `\`, `E'\\'`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := QuoteLiteral(tt.in)
			assert.Equal(t, tt.want, got)

			// Whatever the setting of standard_conforming_strings, the literal must be exactly
			// one literal that decodes back to the original input.
			for _, scsOff := range []bool{false, true} {
				val, n, ok := parseSQLLiteral(got, scsOff)
				require.True(t, ok, "not a well-formed literal: %s (scs off=%v)", got, scsOff)
				assert.Equal(t, len(got), n, "literal ended early, trailing SQL would be exposed: %s", got)
				assert.Equal(t, tt.in, val)
			}
		})
	}
}

// Randomised round-trip over the characters that matter for literal termination.
func Test_QuoteLiteral_roundTrip(t *testing.T) {
	t.Parallel()

	alphabet := []string{"'", "'", "\\", "\\", ";", " ", ")", "(", "-", "-", "/", "*", "\"", "$", "E", "x", "%", ".", "\n"}
	rng := rand.New(rand.NewSource(1))
	for iter := 0; iter < 20000; iter++ {
		var b strings.Builder
		for n := rng.Intn(12); n >= 0; n-- {
			b.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		in := b.String()
		lit := QuoteLiteral(in)
		for _, scsOff := range []bool{false, true} {
			val, n, ok := parseSQLLiteral(lit, scsOff)
			if !ok || n != len(lit) || val != in {
				t.Fatalf("input %q -> %q round-trips wrongly (scs off=%v): value=%q consumed=%d/%d ok=%v",
					in, lit, scsOff, val, n, len(lit), ok)
			}
		}
	}
}

// Names that previously worked must produce byte-identical SQL, so normal collection is unchanged.
func Test_insertDatabaseNames_unchangedForOrdinaryNames(t *testing.T) {
	t.Parallel()
	def := &QueryDefinition{query: `x IN (%DATABASES%)`, dataModels: &[]struct{}{}}

	got := def.insertDatabaseNames(collection.DatabaseList{"postgres": {}})
	require.NotNil(t, got)
	assert.Equal(t, `x IN ('postgres')`, got.query)

	got = def.insertDatabaseNames(collection.DatabaseList{"my-db_1": {}})
	assert.Equal(t, `x IN ('my-db_1')`, got.query)
}

func Test_insertDatabaseNames_empty(t *testing.T) {
	t.Parallel()
	def := &QueryDefinition{query: `x IN (%DATABASES%)`, dataModels: &[]struct{}{}}
	assert.Nil(t, def.insertDatabaseNames(collection.DatabaseList{}))
}

func Test_insertDatabaseNames_maliciousName(t *testing.T) {
	t.Parallel()
	def := &QueryDefinition{query: `SELECT 1 WHERE d IN (%DATABASES%);`, dataModels: &[]struct{}{}}

	evil := `x'); INSERT INTO exec_log VALUES ('db'); --`
	got := def.insertDatabaseNames(collection.DatabaseList{evil: {}})
	require.NotNil(t, got)
	assert.Equal(t, `SELECT 1 WHERE d IN ('x''); INSERT INTO exec_log VALUES (''db''); --');`, got.query)
}

func Test_insertSchemaTables(t *testing.T) {
	t.Parallel()
	def := &QueryDefinition{query: `x IN (%SCHEMA_TABLES%)`, dataModels: &[]struct{}{}}

	t.Run("ordinary", func(t *testing.T) {
		got := def.insertSchemaTables(collection.SchemaList{"public": {"users": nil}})
		require.NotNil(t, got)
		assert.Equal(t, `x IN ('public.users')`, got.query)
	})
	t.Run("multiple", func(t *testing.T) {
		got := def.insertSchemaTables(collection.SchemaList{"s1": {"a": nil, "b": nil}})
		require.NotNil(t, got)
		assert.Contains(t, []string{`x IN ('s1.a','s1.b')`, `x IN ('s1.b','s1.a')`}, got.query)
	})
	t.Run("empty", func(t *testing.T) {
		assert.Nil(t, def.insertSchemaTables(collection.SchemaList{}))
		assert.Nil(t, def.insertSchemaTables(collection.SchemaList{"public": {}}))
	})
	t.Run("malicious table", func(t *testing.T) {
		got := def.insertSchemaTables(collection.SchemaList{"public": {`t'); DROP TABLE x; --`: nil}})
		require.NotNil(t, got)
		assert.Equal(t, `x IN ('public.t''); DROP TABLE x; --')`, got.query)
	})
	t.Run("malicious schema", func(t *testing.T) {
		got := def.insertSchemaTables(collection.SchemaList{`s') OR ('1'='1`: {"t": nil}})
		require.NotNil(t, got)
		assert.Equal(t, `x IN ('s'') OR (''1''=''1.t')`, got.query)
	})
	t.Run("backslash", func(t *testing.T) {
		got := def.insertSchemaTables(collection.SchemaList{"public": {`t\`: nil}})
		require.NotNil(t, got)
		assert.Equal(t, `x IN (E'public.t\\')`, got.query)
	})
}

func Test_insertSchemaTableIndexes(t *testing.T) {
	t.Parallel()
	def := &QueryDefinition{query: `x IN (%SCHEMA_TABLE_INDEXES%)`, dataModels: &[]struct{}{}}

	t.Run("ordinary", func(t *testing.T) {
		got := def.insertSchemaTableIndexes(collection.SchemaList{"public": {"users": {"users_pkey"}}})
		require.NotNil(t, got)
		assert.Equal(t, `x IN ('public.users.users_pkey')`, got.query)
	})
	t.Run("empty", func(t *testing.T) {
		assert.Nil(t, def.insertSchemaTableIndexes(collection.SchemaList{}))
		assert.Nil(t, def.insertSchemaTableIndexes(collection.SchemaList{"public": {"users": {}}}))
	})
	t.Run("malicious index", func(t *testing.T) {
		got := def.insertSchemaTableIndexes(collection.SchemaList{"public": {"users": {`i'); DROP TABLE x; --`}}})
		require.NotNil(t, got)
		assert.Equal(t, `x IN ('public.users.i''); DROP TABLE x; --')`, got.query)
	})
	t.Run("malicious everywhere", func(t *testing.T) {
		got := def.insertSchemaTableIndexes(collection.SchemaList{`'s`: {`t'`: {`'i'`}}})
		require.NotNil(t, got)
		assert.Equal(t, `x IN ('''s.t''.''i''')`, got.query)
	})
}

// A name that contains another placeholder must not be re-expanded.
func Test_insert_namesContainingPlaceholders(t *testing.T) {
	t.Parallel()
	def := &QueryDefinition{query: `a IN (%SCHEMA_TABLES%) AND b IN (%DATABASES%)`, dataModels: &[]struct{}{}}
	got := def.insertSchemaTables(collection.SchemaList{"s": {"%DATABASES%": nil}})
	require.NotNil(t, got)
	assert.Equal(t, `a IN ('s.%DATABASES%') AND b IN (%DATABASES%)`, got.query)
}

// Every injected literal in a built query must be well-formed and end exactly where expected.
func Test_insert_builtQueriesContainOnlyWellFormedLiterals(t *testing.T) {
	t.Parallel()
	hostile := []string{"a'b", `a\b`, `x'); DROP TABLE t; --`, `'`, `\`, `''`, `\'`, `'\`}
	for _, name := range hostile {
		def := &QueryDefinition{query: `[%DATABASES%]`, dataModels: &[]struct{}{}}
		got := def.insertDatabaseNames(collection.DatabaseList{name: {}})
		require.NotNil(t, got)
		inner := strings.TrimSuffix(strings.TrimPrefix(got.query, "["), "]")
		for _, scsOff := range []bool{false, true} {
			val, n, ok := parseSQLLiteral(inner, scsOff)
			require.True(t, ok, "name %q -> %q", name, inner)
			assert.Equal(t, len(inner), n, "name %q leaked SQL after literal: %q", name, inner)
			assert.Equal(t, name, val)
		}
	}
}
