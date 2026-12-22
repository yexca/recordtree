package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
)

// sourceKeyPayload declares its fields in name order. Together with compact output and null for
// a missing date, that makes the hashed bytes equal those of the Python implementation.
type sourceKeyPayload struct {
	ActorRaw     string  `json:"actor_raw"`
	DeliveryDate *string `json:"delivery_date"`
	EntryDate    *string `json:"entry_date"`
	SourceName   string  `json:"source_name"`
	Title        string  `json:"title"`
	UploadTitle  string  `json:"upload_title"`
}

// BuildSourceKey returns the hash that identifies a record by its actor, dates, titles, and source.
func BuildSourceKey(record *ImportRecord) string {
	payload, err := json.Marshal(&sourceKeyPayload{
		ActorRaw:     NormalizeSearchText(record.ActorRaw),
		DeliveryDate: record.DeliveryDate,
		EntryDate:    record.EntryDate,
		SourceName:   NormalizeSearchText(record.SourceName),
		Title:        NormalizeSearchText(record.Title),
		UploadTitle:  NormalizeSearchText(record.UploadTitle),
	}, jsontext.AllowInvalidUTF8(true))
	if err != nil {
		panic(err) // Strings always encode when invalid UTF-8 is allowed.
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}
