package spool

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"strings"

	"omny.dev/proxy/internal/model"
)

var ErrOversize = errors.New("record exceeds spool limit")

const MaxRecord = 256 << 10
const maxSegment = 512 << 10
const maxCount = 256
const headerSize = 12

type record struct {
	Offset int64
	Raw    []byte
	Entry  model.Entry
}

type damage struct {
	start, end int64
	reason     string
}

// Проверка длины заголовка и контрольной суммы до разбора записи.
func scan(r io.ReaderAt, size int64) ([]record, []damage, error) {
	var records []record
	var broken []damage
	for pos := int64(0); pos < size; {
		if pos >= maxSegment || len(records)+len(broken) >= maxCount {
			broken = append(broken, damage{pos, size, "oversized_segment"})
			break
		}
		var h [headerSize]byte
		if size-pos < headerSize {
			broken = append(broken, damage{pos, size, "incomplete_header"})
			break
		}
		if _, err := r.ReadAt(h[:], pos); err != nil {
			return nil, nil, err
		}
		n := binary.BigEndian.Uint32(h[:4])
		end := pos + headerSize + int64(n)
		if binary.BigEndian.Uint32(h[4:8]) != ^n || n > MaxRecord || end > size {
			broken = append(broken, damage{pos, size, "invalid_length"})
			break
		}
		raw := make([]byte, n)
		if _, err := r.ReadAt(raw, pos+headerSize); err != nil {
			return nil, nil, err
		}
		var e model.Entry
		if crc32.ChecksumIEEE(raw) != binary.BigEndian.Uint32(h[8:]) || json.Unmarshal(raw, &e) != nil || !valid(e) {
			broken = append(broken, damage{pos, end, "invalid_record"})
		} else {
			records = append(records, record{pos, raw, e})
		}
		pos = end
	}
	return records, broken, nil
}

func valid(e model.Entry) bool {
	id := e.Value.SampleID
	addressOK := e.Value.ItemID != 0 && e.Value.Key != ""
	if l := e.Log; l != nil {
		addressOK = l.Host == e.Host && l.SampleID == id && l.Clock > 0 && l.NS >= 0 && l.NS < 1e9 && l.Source != ""
	}
	return e.Host != "" && e.HostID != 0 && e.ConfigID != "" && addressOK && e.Enqueued > 0 && id != "" && len(id) <= 128 &&
		strings.TrimSpace(id) == id && !strings.ContainsRune(id, 0)
}

func encode(e model.Entry) ([]byte, error) {
	if !valid(e) {
		return nil, errors.New("incomplete spool address")
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxRecord {
		return nil, ErrOversize
	}
	b := make([]byte, headerSize+len(raw))
	n := uint32(len(raw))
	binary.BigEndian.PutUint32(b, n)
	binary.BigEndian.PutUint32(b[4:], ^n)
	binary.BigEndian.PutUint32(b[8:], crc32.ChecksumIEEE(raw))
	copy(b[headerSize:], raw)
	return b, nil
}
