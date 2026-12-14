package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReportForegroundOverlappingWrites(t *testing.T) {
	require.False(t, ReportWriteActive())
	request := BeginReportForeground(ReportForegroundRequest)
	defer request.Finish(false)
	assert.False(t, ReportWriteActive())
	settlement := BeginReportForeground(ReportForegroundSettlement)
	write := BeginReportForeground(ReportForegroundLog)
	assert.True(t, ReportWriteActive())
	settlement.Finish(false)
	assert.True(t, ReportWriteActive())
	write.Finish(true)
	assert.False(t, ReportWriteActive())
}
