package model

// IsAllCustomerDetail identifies the selected-column CSV format whose files
// contain only data rows after the header.
func (f CustomerExportFilters) IsAllCustomerDetail() bool {
	return f.Statement == nil && f.DetailColumns != nil && f.Consumption != nil &&
		f.Consumption.Filter.View == "admin" && f.Consumption.Filter.UserID == 0
}

// CountExportFileRows counts the recorded rows in the supplied files. Callers
// recovering a job supply only committed files.
func CountExportFileRows(files []CustomerExportArtifactFile) int64 {
	var rows int64
	for _, file := range files {
		rows += file.LineCount
	}
	return rows
}
