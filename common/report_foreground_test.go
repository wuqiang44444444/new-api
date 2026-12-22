package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReportForegroundOverlappingWrites(t *testing.T) {
	before := CurrentReportForeground()
	settlement := BeginReportForeground(ReportForegroundSettlement)
	write := BeginReportForeground(ReportForegroundLog)
	settlement.Finish(false)
	write.Finish(true)
	after := CurrentReportForeground()
	assert.Equal(t, before.Active, after.Active)
	for _, op := range []ReportForegroundOperation{ReportForegroundSettlement, ReportForegroundLog} {
		assert.Equal(t, before.Operations[op].Completed+1, after.Operations[op].Completed)
	}
	assert.Equal(t, before.Operations[ReportForegroundSettlement].Failed, after.Operations[ReportForegroundSettlement].Failed)
	assert.Equal(t, before.Operations[ReportForegroundLog].Failed+1, after.Operations[ReportForegroundLog].Failed)
}
