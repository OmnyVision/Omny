package spool

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"strings"
	"testing"

	"omny.dev/pkg/protocol"
	"omny.dev/proxy/internal/model"
)

// Use a copy of a prospective frame. Never let a legacy process recover a
// real volume: its recovery would classify this CRC-valid log as damaged.
func TestLegacySpoolRollback(t *testing.T) {
	id := "ol1:" + strings.Repeat("a", 32) + ":" + strings.Repeat("b", 32) + ":" + strings.Repeat("c", 64)
	e := model.Entry{Host: "vm", HostID: 1, Enqueued: 1, ConfigID: "assignment", Value: model.Value{SampleID: id}, Log: &protocol.LogEntry{Host: "vm", Source: "test", Clock: 1, SampleID: id}}
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, headerSize)
	n := uint32(len(raw))
	binary.BigEndian.PutUint32(frame, n)
	binary.BigEndian.PutUint32(frame[4:], ^n)
	binary.BigEndian.PutUint32(frame[8:], crc32.ChecksumIEEE(raw))
	frame = append(frame, raw...)
	copyOfFrame := bytes.Clone(frame)
	good, broken, err := scan(bytes.NewReader(copyOfFrame), int64(len(frame)))
	if err != nil || len(good) != 0 || len(broken) != 1 || broken[0].reason != "invalid_record" || !bytes.Equal(frame, copyOfFrame) {
		t.Fatal(good, broken, err)
	}
}
