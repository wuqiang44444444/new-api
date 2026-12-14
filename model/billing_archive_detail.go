package model

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/klauspost/compress/zstd"
)

// Keep lookup keys uncompressed. Only the archive reader decodes the rows
// selected for the caller. Live logs and live report lines remain untouched.
type archivedBillingDetail struct {
	Generation string `gorm:"primaryKey;size:32"`
	SourceID   int64  `gorm:"primaryKey;autoIncrement:false"`
	UserID     int    `gorm:"index:idx_archive_customer,priority:1"`
	CreatedAt  int64  `gorm:"index:idx_archive_customer,priority:2"`
	TokenID    int
	ChannelID  int
	Charge     int64
	Codec      int
	Size       int
	Digest     string `gorm:"size:64"`
	Payload    []byte
}

const archiveDetailLimit = 8 << 20

var errArchiveIntegrity = errors.New("archive contents unavailable or inconsistent")

type billingDetailCodec struct {
	writer *zstd.Encoder
	reader *zstd.Decoder
}

func newBillingDetailCodec() (*billingDetailCodec, error) {
	writer, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedFastest))
	if err != nil {
		return nil, err
	}
	reader, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(archiveDetailLimit), zstd.WithDecodeAllCapLimit(true))
	if err != nil {
		writer.Close()
		return nil, err
	}
	return &billingDetailCodec{writer, reader}, nil
}

func (c *billingDetailCodec) close() { c.reader.Close(); c.writer.Close() }

func (c *billingDetailCodec) encode(line billingReportLine) (archivedBillingDetail, error) {
	raw, err := common.Marshal(line)
	if err != nil || len(raw) > archiveDetailLimit || line.SourceID <= 0 || line.Generation == "" {
		return archivedBillingDetail{}, errArchiveIntegrity
	}
	row := archivedBillingDetail{Generation: line.Generation, SourceID: line.SourceID, UserID: line.UserID, CreatedAt: line.CreatedAt, TokenID: line.TokenID, ChannelID: line.ChannelID, Charge: line.CustomerCharge, Codec: 1, Size: len(raw), Digest: fmt.Sprintf("%x", sha256.Sum256(raw))}
	row.Payload = c.writer.EncodeAll(raw, nil)
	return row, nil
}
func (c *billingDetailCodec) decode(row archivedBillingDetail) (billingReportLine, error) {
	var line billingReportLine
	if row.Codec != 1 || row.Size <= 0 || row.Size > archiveDetailLimit || len(row.Payload) > c.writer.MaxEncodedSize(row.Size) {
		return line, errArchiveIntegrity
	}
	raw, err := c.reader.DecodeAll(row.Payload, make([]byte, 0, row.Size))
	if err != nil || len(raw) != row.Size || fmt.Sprintf("%x", sha256.Sum256(raw)) != row.Digest || common.Unmarshal(raw, &line) != nil ||
		line.SourceID != row.SourceID || line.Generation != row.Generation || line.UserID != row.UserID || line.TokenID != row.TokenID || line.ChannelID != row.ChannelID || line.CreatedAt != row.CreatedAt || line.CustomerCharge != row.Charge {
		return billingReportLine{}, errArchiveIntegrity
	}
	return line, nil
}
