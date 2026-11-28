package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
	"strconv"
)

// HistorySummary covers one item in a half-open interval, in type, clock, ns and numeric value order.
type HistorySummary struct {
	Count  int64  `json:"count"`
	SHA256 string `json:"sha256"`
}
type HistoryDigest struct {
	h     hash.Hash
	count int64
}

func NewHistoryDigest() *HistoryDigest { return &HistoryDigest{h: sha256.New()} }
func (d *HistoryDigest) Add(kind int, clock, ns int64, value string) error {
	if kind == 0 {
		f, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return err
		}
		value = strconv.FormatFloat(f, 'g', -1, 64)
	}
	if err := json.NewEncoder(d.h).Encode([]any{kind, clock, ns, value}); err != nil {
		return err
	}
	d.count++
	return nil
}
func (d *HistoryDigest) Summary() HistorySummary {
	return HistorySummary{d.count, hex.EncodeToString(d.h.Sum(nil))}
}
