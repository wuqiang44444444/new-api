package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func reconciliationTestCells(t *testing.T, columns []reconciliationCSVColumn, row []string) map[string]string {
	t.Helper()
	require.Len(t, row, len(columns))
	values := make(map[string]string, len(columns))
	for index, column := range columns {
		values[column.key] = row[index]
	}
	return values
}
