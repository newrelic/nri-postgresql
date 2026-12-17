package metrics

import (
	"reflect"
	"strings"

	"github.com/newrelic/nri-postgresql/src/collection"
)

// QueryDefinition holds the query and the unmarshall model
type QueryDefinition struct {
	query      string
	dataModels interface{}
}

// GetQuery returns the query of the QueryDefinition
func (qd QueryDefinition) GetQuery() string {
	return qd.query
}

// GetDataModels returns the data models of the QueryDefinition
func (qd QueryDefinition) GetDataModels() interface{} {
	ptr := reflect.New(reflect.ValueOf(qd.dataModels).Type())
	return ptr.Interface()
}

// quoteLiteral returns s as a safely quoted SQL string literal, mirroring libpq's PQescapeLiteral.
// Database, schema, table and index names are chosen by whoever can create them on the monitored
// server and the resulting query is sent via the simple query protocol, so they must never be
// able to terminate the literal. Quotes are doubled; if a backslash is present it is doubled too
// and the literal is prefixed with E so the result is correct regardless of
// standard_conforming_strings.
func quoteLiteral(s string) string {
	escaped := strings.ReplaceAll(s, "'", "''")
	if strings.Contains(escaped, `\`) {
		return "E'" + strings.ReplaceAll(escaped, `\`, `\\`) + "'"
	}
	return "'" + escaped + "'"
}

func (qd QueryDefinition) insertDatabaseNames(databases collection.DatabaseList) *QueryDefinition {
	schemaDBs := make([]string, 0)
	for schemaDB := range databases {
		schemaDBs = append(schemaDBs, quoteLiteral(schemaDB))
	}

	if len(schemaDBs) == 0 {
		return nil
	}

	schemaDBString := strings.Join(schemaDBs, ",")

	newDBDef := &QueryDefinition{
		dataModels: qd.dataModels,
		query:      strings.Replace(qd.query, `%DATABASES%`, schemaDBString, 1),
	}

	return newDBDef
}

func (qd QueryDefinition) insertSchemaTables(schemaList collection.SchemaList) *QueryDefinition {
	schemaTables := make([]string, 0)
	for schema, tableList := range schemaList {
		for table := range tableList {
			schemaTables = append(schemaTables, quoteLiteral(schema+"."+table))
		}
	}

	if len(schemaTables) == 0 {
		return nil
	}

	schemaTablesString := strings.Join(schemaTables, ",")

	newTableDef := &QueryDefinition{
		dataModels: qd.dataModels,
		query:      strings.Replace(qd.query, `%SCHEMA_TABLES%`, schemaTablesString, 1),
	}

	return newTableDef
}

func (qd QueryDefinition) insertSchemaTableIndexes(schemaList collection.SchemaList) *QueryDefinition {
	schemaTableIndexes := make([]string, 0)
	for schema, tableList := range schemaList {
		for table, indexList := range tableList {
			for _, index := range indexList {
				schemaTableIndexes = append(schemaTableIndexes, quoteLiteral(schema+"."+table+"."+index))
			}
		}
	}

	if len(schemaTableIndexes) == 0 {
		return nil
	}

	schemaTableIndexString := strings.Join(schemaTableIndexes, ",")

	newIndexDef := &QueryDefinition{
		dataModels: qd.dataModels,
		query:      strings.Replace(qd.query, `%SCHEMA_TABLE_INDEXES%`, schemaTableIndexString, 1),
	}

	return newIndexDef
}
