package model

import "context"

// Load only public names before a log cursor reserves the shared connection.
func logExportChannelNames(ctx context.Context) (map[int]string, error) {
	var rows []struct {
		ID   int
		Name string
	}
	if err := DB.WithContext(ctx).Model(&Channel{}).Select("id", "name").Scan(&rows).Error; err != nil {
		return nil, err
	}
	names := make(map[int]string, len(rows))
	for _, row := range rows {
		names[row.ID] = row.Name
	}
	return names, nil
}
