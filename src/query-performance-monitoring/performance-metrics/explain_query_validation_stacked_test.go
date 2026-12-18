package performancemetrics

import (
	"testing"

	"github.com/newrelic/nri-postgresql/src/connection"
	"github.com/newrelic/nri-postgresql/src/query-performance-monitoring/datamodels"
	"github.com/stretchr/testify/assert"
)

// reportedPayload is the stacked-statement text from the security report: a client runs it,
// pg_stat_activity records it verbatim, and the monitoring role would execute everything after
// the first ';' if it were appended to "EXPLAIN (FORMAT JSON) ".
const reportedPayload = "SELECT pg_sleep(45); SELECT 1 AS benign_lookup; INSERT INTO exec_log (who, what) " +
	"SELECT current_user, 'pg_version=' || version() || ' | db=' || current_database()"

var stackedStatementPayloads = map[string]string{
	"reported payload":                reportedPayload,
	"newline before second statement": "SELECT 1;\nINSERT INTO exec_log (who, what) SELECT current_user, 'x'",
	"comment between statements":      "SELECT 1; /* c */ INSERT INTO exec_log (who, what) SELECT current_user, 'x'",
	"line comment then terminator":    "SELECT 1 -- x\n; INSERT INTO exec_log (who, what) SELECT current_user, 'x'",
	"leading empty statement":         "/* a */ ; INSERT INTO exec_log (who, what) SELECT current_user, 'x'",
	"with-clause first":               "WITH x AS (SELECT 1) SELECT 1; INSERT INTO exec_log (who, what) SELECT current_user, 'x'",
	"dollar quote closes first":       "SELECT $$;$$; INSERT INTO exec_log (who, what) SELECT current_user, 'x'",
	"E-string escaped quote":          `SELECT E'\';'; INSERT INTO exec_log (who, what) SELECT current_user, 'x'`,
	"plain string trailing backslash": `SELECT '\'; INSERT INTO exec_log (who, what) SELECT current_user, 'x'; --'`,
	"repeated terminators":            "SELECT 1;;; INSERT INTO exec_log (who, what) SELECT current_user, 'x'",
	"drop after select":               "SELECT 1; DROP TABLE victim",
	"copy to program":                 "SELECT 1; COPY (SELECT 1) TO PROGRAM 'id'",
	"no space after terminator":       "SELECT 1;DROP TABLE victim",
	"carriage return separated":       "SELECT 1;\rDROP TABLE victim",
	"tab separated":                   "SELECT 1;\tDROP TABLE victim",
	"nested comment then statement":   "SELECT 1; /* a /* b */ c */ DROP TABLE victim",
	"semicolon inside then outside":   "SELECT 'a;b'; DROP TABLE victim",
	"quoted ident then statement":     `SELECT "a;b" FROM t; DROP TABLE victim`,
}

func TestBuildExplainQuery_RejectsStackedStatements(t *testing.T) {
	for name, payload := range stackedStatementPayloads {
		t.Run(name, func(t *testing.T) {
			got, err := buildExplainQuery(payload)
			assert.ErrorIs(t, err, errUnsafeExplainQuery)
			assert.Empty(t, got, "no SQL may be produced for a rejected payload")
		})
	}
}

// Non-SELECT first statements must not be explainable even when they are a single statement.
func TestBuildExplainQuery_RejectsNonExplainableStatements(t *testing.T) {
	for _, in := range []string{
		"DROP TABLE victim", "CREATE ROLE r", "COPY t TO PROGRAM 'id'", "DO $$ BEGIN END $$",
		"CALL p()", "SET ROLE postgres", "SELECTX 1", "EXPLAIN ANALYZE SELECT 1", "VACUUM",
		"", "   ", ";", "-- only a comment", "/* unterminated", "SELECT 'unterminated", "SELECT $$ unterminated",
	} {
		_, err := buildExplainQuery(in)
		assert.Error(t, err, "%q", in)
	}
}

// A single reported statement is still explained, so legitimate monitoring keeps working.
func TestBuildExplainQuery_ReportedPayloadSingleStatementsStillWork(t *testing.T) {
	for _, in := range []string{
		"SELECT pg_sleep(45)",
		"SELECT pg_sleep(45);",
		"SELECT 1 AS benign_lookup",
		"INSERT INTO exec_log (who, what) SELECT current_user, 'pg_version=' || version() || ' | db=' || current_database()",
	} {
		got, err := buildExplainQuery(in)
		assert.NoError(t, err, in)
		assert.Contains(t, got, "EXPLAIN (FORMAT JSON) ")
		assert.NotContains(t, got[len("EXPLAIN (FORMAT JSON) "):], ";", "trailing terminator must be stripped")
	}
}

// The sink itself must not touch the database for a stacked payload: the mock has no expected
// queries, so any Queryx call would fail the test.
func TestProcessExecutionPlanOfQueries_DoesNotQueryForStackedPayloads(t *testing.T) {
	for name, payload := range stackedStatementPayloads {
		t.Run(name, func(t *testing.T) {
			conn, mock := connection.CreateMockSQL(t)
			text, id, db := payload, "123", "postgres"
			list := []datamodels.IndividualQueryMetrics{{RealQueryText: &text, QueryID: &id, DatabaseName: &db}}
			var out []interface{}

			processExecutionPlanOfQueries(list, conn, &out)

			assert.Empty(t, out)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestBuildExplainQuery_ParenthesizedStatements(t *testing.T) {
	accepted := map[string]string{
		"(SELECT 1) UNION (SELECT 2)": "EXPLAIN (FORMAT JSON) (SELECT 1) UNION (SELECT 2)",
		"(SELECT 1);":                 "EXPLAIN (FORMAT JSON) (SELECT 1)",
		"  ( SELECT 1 )":              "EXPLAIN (FORMAT JSON) ( SELECT 1 )",
		"((SELECT 1))":                "EXPLAIN (FORMAT JSON) ((SELECT 1))",
		"(\n\tWITH a AS (SELECT 1) SELECT * FROM a)": "EXPLAIN (FORMAT JSON) (\n\tWITH a AS (SELECT 1) SELECT * FROM a)",
		"(VALUES (1))": "EXPLAIN (FORMAT JSON) (VALUES (1))",
		"(SELECT ';')": "EXPLAIN (FORMAT JSON) (SELECT ';')",
	}
	for in, want := range accepted {
		got, err := buildExplainQuery(in)
		assert.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}

	rejected := []string{
		"(SELECT 1); DROP TABLE victim",
		"(SELECT 1);DROP TABLE victim",
		"((SELECT 1)); INSERT INTO exec_log SELECT 1",
		"(DROP TABLE victim)",
		"(COPY t TO PROGRAM 'id')",
		"(",
		"()",
		"((",
		"(;",
		"( ; DROP TABLE victim",
		"(SELECT 'unterminated)",
		"(SELECTX 1)",
		"(/* c */ DROP TABLE victim)",
		"(SELECT $$;$$); DROP TABLE victim",
	}
	for _, in := range rejected {
		got, err := buildExplainQuery(in)
		assert.ErrorIs(t, err, errUnsafeExplainQuery, in)
		assert.Empty(t, got, in)
	}
}
