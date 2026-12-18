package commonutils

import (
	"sort"
	"strings"
	"testing"

	"github.com/newrelic/nri-postgresql/src/collection"
	"github.com/stretchr/testify/assert"
)

func dbListOf(names ...string) collection.DatabaseList {
	l := collection.DatabaseList{}
	for _, n := range names {
		l[n] = collection.SchemaList{}
	}
	return l
}

func TestGetDatabaseListInString_Escaping(t *testing.T) {
	tests := []struct {
		name string
		db   string
		want string
	}{
		{"plain name", "mydb", `'mydb'`},
		{"single quote is doubled", "a'b", `'a''b'`},
		{"injection attempt cannot close the literal", "x') OR 1=1; DROP TABLE t;--", `'x'') OR 1=1; DROP TABLE t;--'`},
		{"only a quote", "'", `''''`},
		{"backslash switches to E-string", `a\b`, `E'a\\b'`},
		{"backslash then quote", `a\'b`, `E'a\\''b'`},
		{"trailing backslash cannot escape closing quote", `a\`, `E'a\\'`},
		{"double quote untouched", `a"b`, `'a"b'`},
		{"unicode and spaces", "données 日本", `'données 日本'`},
		{"percent verbs untouched", "a%sb", `'a%sb'`},
		{"empty name", "", `''`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, GetDatabaseListInString(dbListOf(tt.db)))
		})
	}
}

func TestGetDatabaseListInString_Multiple(t *testing.T) {
	got := GetDatabaseListInString(dbListOf("db1", "o'db", `b\s`))
	parts := strings.Split(got, ",")
	sort.Strings(parts)
	want := []string{`'db1'`, `'o''db'`, `E'b\\s'`}
	sort.Strings(want)
	assert.Equal(t, want, parts)
}

func TestGetDatabaseListInString_NilMap(t *testing.T) {
	assert.Equal(t, "", GetDatabaseListInString(nil))
}

// Whatever the name, the produced literal must stay balanced: after removing
// doubled quotes, no quote may remain between the delimiters.
func TestGetDatabaseListInString_LiteralStaysClosed(t *testing.T) {
	hostile := []string{"'", "''", "'; select 1; --", `\'`, `\\'`, "a'b'c", "')--", `\`, "x\\"}
	for _, h := range hostile {
		got := GetDatabaseListInString(dbListOf(h))
		body := strings.TrimPrefix(got, "E")
		if !assert.True(t, strings.HasPrefix(body, "'") && strings.HasSuffix(body, "'") && len(body) >= 2, got) {
			continue
		}
		inner := body[1 : len(body)-1]
		assert.NotContains(t, strings.ReplaceAll(inner, "''", ""), "'", "unescaped quote in %q", got)
	}
}

func TestIsValidQueryID(t *testing.T) {
	valid := []string{"0", "1", "-1", "-123", "9223372036854775807", "-9223372036854775808", "4294967296"}
	for _, id := range valid {
		assert.True(t, IsValidQueryID(id), id)
	}
	invalid := []string{
		"", " ", "abc", "query1", "1.5", "1e3", "0x10", "+1", "007", "-0", "--1", "- 1",
		" 1", "1 ", "1\n", "1;", "1; DROP TABLE t", "1 OR 1=1", "1) OR (1=1", "'1'", "1--",
		"9223372036854775808", "-9223372036854775809", "99999999999999999999", "١٢٣", "NULL",
	}
	for _, id := range invalid {
		assert.False(t, IsValidQueryID(id), "%q", id)
	}
}

// Query IDs observed in a production Query performance view (pg_stat_statements.queryid):
// signed 64-bit values, roughly half negative, some close to the int64 limits.
func TestIsValidQueryID_ObservedProductionIDs(t *testing.T) {
	for _, id := range []string{
		"6282198458305736286", "-2087149607583522492", "-1553908571940334416", "-8063310036254464849",
		"-2426060425841380948", "7188871700924226481", "1075386717631099318", "5450970552225770639",
		"3878591499739004459", "-7109547581575598818", "-4711405179842087722", "4572181815280529628",
	} {
		assert.True(t, IsValidQueryID(id), id)
	}
}
