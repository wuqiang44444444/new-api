package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMonthMigrationCLIRejectsUnsafeInvocation(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("SQL_DSN", "postgres://invalid.invalid/db")
	t.Setenv("LOG_SQL_DSN", "")
	for _, args := range [][]string{nil, {"--apply"}, {"--apply", "--verify"}, {"--apply", "--backup-confirmed", "--inspect"}, {"--rollback"}} {
		var out, stderr bytes.Buffer
		require.Equal(t, 2, runMonthMigrationCLI(args, &out, &stderr))
		assert.Empty(t, out.String())
		assert.Contains(t, stderr.String(), "--backup-confirmed")
	}
	t.Setenv("LOG_SQL_DSN", "separate-store")
	var out, stderr bytes.Buffer
	require.Equal(t, 2, runMonthMigrationCLI([]string{"--apply", "--backup-confirmed"}, &out, &stderr))
	assert.NotContains(t, stderr.String(), "invalid.invalid")
	assert.NotContains(t, stderr.String(), "separate-store")
}
