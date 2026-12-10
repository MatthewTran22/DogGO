package sqlc

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

// ChannelResults is the channel_results column of alert_queue and
// alert_history: channel name to the outcome of that channel's latest delivery
// attempt ("sent", "transient", "permanent" or "unavailable"; see
// notify.Outcome).
//
// The column's type is the channel_results domain over jsonb (migration
// 000020). pgx has no codec for the domain's OID, so the type converts itself
// through JSON text with driver.Valuer and sql.Scanner. The column is NOT
// NULL, so a nil map is stored as {}.
type ChannelResults map[string]string

// Value encodes the map as a JSON object; nil becomes {}.
func (c ChannelResults) Value() (driver.Value, error) {
	if c == nil {
		return "{}", nil
	}
	b, err := json.Marshal(map[string]string(c))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// Scan decodes a JSON object read from the database.
func (c *ChannelResults) Scan(src any) error {
	var b []byte
	switch v := src.(type) {
	case string:
		b = []byte(v)
	case []byte:
		b = v
	case nil:
		*c = ChannelResults{}
		return nil
	default:
		return fmt.Errorf("channel_results: cannot scan %T", src)
	}
	m := ChannelResults{}
	if err := json.Unmarshal(b, &m); err != nil {
		return fmt.Errorf("channel_results: %w", err)
	}
	*c = m
	return nil
}
