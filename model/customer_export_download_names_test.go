package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomerExportDownloadNamesFollowFrozenScope(t *testing.T) {
	zone := UsageAnalyticsZone()
	month := time.Date(2026, 11, 1, 0, 0, 0, 0, zone)
	created := time.Date(2026, 12, 2, 19, 17, 41, 0, zone).Unix()
	for _, tt := range []struct {
		name, kind, base, extension, customerName, language string
		target, parts                                       int
		start, end                                          time.Time
	}{
		{"whole month", CustomerExportJobTypeUsageLogs, "usage-logs-示例客户-2026-11-20261202-191741", ".csv", "示例客户", "zh", 190, 1, month, month.AddDate(0, 1, 0)},
		{"single day and parts", CustomerExportJobTypeUsageLogs, "usage-logs-2026-11-30-20261202-191741", ".csv", "", "zh", 190, 2, month.AddDate(0, 0, 29), month.AddDate(0, 1, 0)},
		{"date range", CustomerExportJobTypeUsageLogs, "usage-logs-2026-11-12_to_2026-11-14-20261202-191741", ".csv", "", "zh", 190, 1, month.AddDate(0, 0, 11), month.AddDate(0, 0, 14)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			filters, err := common.Marshal(CustomerExportFilters{StartTimestamp: tt.start.Unix(), EndTimestamp: tt.end.Unix(), Language: tt.language})
			require.NoError(t, err)
			artifact := CustomerExportArtifact{Files: make([]CustomerExportArtifactFile, tt.parts)}
			for i := range artifact.Files {
				artifact.Files[i] = CustomerExportArtifactFile{FileName: "stored" + tt.extension, ObjectKey: "private-key"}
			}
			artifactJSON, err := common.Marshal(artifact)
			require.NoError(t, err)
			job := CustomerExportJob{
				JobType: tt.kind, TargetUserId: tt.target, CreatedAt: created,
				Filters: string(filters), Status: CustomerExportJobStatusSucceeded, Artifact: string(artifactJSON),
			}
			base := tt.base
			names := job.DownloadNames(&artifact, tt.customerName)

			if tt.parts == 1 {
				assert.Equal(t, []string{base + tt.extension}, names)
			} else {
				assert.Equal(t, []string{base + "-part01.csv", base + "-part02.csv"}, names)
			}
			view := job.ToView()
			require.NotNil(t, view.Artifact)
			viewNames := job.DownloadNames(&artifact, "")
			for i, file := range view.Artifact.Files {
				assert.Equal(t, viewNames[i], file.FileName)
				assert.NotContains(t, file.FileName, "user190")
				assert.Empty(t, file.ObjectKey)
			}
			assert.Equal(t, artifact.Files, job.DecodeArtifact().Files)
		})
	}
}

func TestCustomerDownloadLabelKeepsReadableFilenameCharacters(t *testing.T) {
	assert.Equal(t, "示例客户-财务", safeCustomerFilenameLabel(" 示例客户/财务\r\n "))
	assert.Equal(t, "test13@tokenai.page", safeCustomerFilenameLabel("test13@tokenai.page"))
	assert.Empty(t, safeCustomerFilenameLabel("../"))
	assert.LessOrEqual(t, len(safeCustomerFilenameLabel(strings.Repeat("客", 60))), 84)
}
