package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingArchiveDetailIsolation(t *testing.T) {
	c, err := newBillingDetailCodec()
	require.NoError(t, err)
	defer c.close()
	line := billingReportLine{Generation: "day", SourceID: 13, UserID: 2, TokenID: 7, LogType: LogTypeRefund, CustomerCharge: -315, OriginalExact: "19.00000000000000099", Customer: `{"quantity":"1.125"}`}
	row, err := c.encode(line)
	require.NoError(t, err)
	decoded, err := c.decode(row)
	require.NoError(t, err)
	assert.Equal(t, line, decoded)
	other := row
	other.UserID++
	_, err = c.decode(other)
	assert.ErrorIs(t, err, errArchiveIntegrity)
	other = row
	other.Size = archiveDetailLimit + 1
	_, err = c.decode(other)
	assert.ErrorIs(t, err, errArchiveIntegrity)
	row.Payload[len(row.Payload)-1] ^= 1
	_, err = c.decode(row)
	assert.ErrorIs(t, err, errArchiveIntegrity)
}
