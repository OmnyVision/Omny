package protocol

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"time"
)

const frameHeaderBytes = 13
const MaxScheduleWireBytes = 4 << 20

type Format string

const (
	Line Format = "line"
	ZBXD Format = "zbxd"
)

func ParseFormat(name string) (Format, error) {
	switch Format(name) {
	case "", Line:
		return Line, nil
	case ZBXD:
		return ZBXD, nil
	}
	return "", fmt.Errorf("unknown agent format %q", name)
}

var ErrMessageSize = errors.New("message exceeds size limit")

// Detect reads only as much of the prefix as required. Buffered bytes remain
// available to Read, including the newline of a short plain-text request.
func Detect(r *bufio.Reader) (Format, error) {
	const magic = "ZBXD"
	for i := range len(magic) {
		b, err := r.Peek(i + 1)
		if err != nil {
			return "", err
		}
		if b[i] != magic[i] {
			return Line, nil
		}
	}
	return ZBXD, nil
}

// Read includes the delimiter in the line limit. A frame's limit covers its body.
func (f Format) Read(r io.Reader, limit int) ([]byte, error) {
	switch f {
	case Line:
		b, err := bufio.NewReader(io.LimitReader(r, int64(limit)+1)).ReadBytes('\n')
		if len(b) > limit || (err == io.EOF && len(b) == limit) {
			return nil, ErrMessageSize
		}
		if err != nil {
			return nil, err
		}
		return bytes.TrimRight(b, "\r\n"), nil
	case ZBXD:
		var h [frameHeaderBytes]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return nil, err
		}
		if string(h[:4]) != "ZBXD" || h[4] != 1 || binary.LittleEndian.Uint32(h[9:]) != 0 {
			return nil, errors.New("unsupported ZBXD header or flags")
		}
		size := binary.LittleEndian.Uint32(h[5:9])
		if int64(size) > int64(limit) {
			return nil, ErrMessageSize
		}
		b := make([]byte, int(size))
		_, err := io.ReadFull(r, b)
		return b, err
	default:
		return nil, fmt.Errorf("unknown format %q", f)
	}
}

func (f Format) Write(w io.Writer, b []byte) error {
	var header [frameHeaderBytes]byte
	switch f {
	case ZBXD:
		if uint64(len(b)) > math.MaxUint32 {
			return ErrMessageSize
		}
		copy(header[:], "ZBXD")
		header[4] = 1
		binary.LittleEndian.PutUint32(header[5:9], uint32(len(b)))
		if err := writeBytes(w, header[:]); err != nil {
			return err
		}
	case Line:
		return writeBytes(w, append(b, '\n'))
	default:
		return fmt.Errorf("unknown format %q", f)
	}
	return writeBytes(w, b)
}

func writeBytes(w io.Writer, b []byte) error {
	if len(b) == 0 {
		return nil
	}
	n, err := w.Write(b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}

type Reply struct {
	Writer io.Writer
	Format Format
}

// ScheduleReadLimit is the limit passed to Read for a complete 4 MiB wire message.
// Line.Read counts its newline; ZBXD.Read counts only the body.
func (f Format) ScheduleReadLimit() int {
	if f == ZBXD {
		return MaxScheduleWireBytes - frameHeaderBytes
	}
	return MaxScheduleWireBytes
}

func (r Reply) JSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	switch v.(type) {
	case ActiveChecksResponse, *ActiveChecksResponse:
		size := len(b)
		if r.Format == Line {
			size++
		}
		if size > r.Format.ScheduleReadLimit() {
			return r.Format.Write(r.Writer, []byte(`{"response":"failed","info":"active schedule exceeds size limit"}`))
		}
	}
	return r.Format.Write(r.Writer, b)
}

type PassiveCheck struct {
	Key     string `json:"key"`
	Timeout int    `json:"timeout"`
}
type CheckRequest struct {
	Request string         `json:"request"`
	Data    []PassiveCheck `json:"data"`
}
type CheckResult struct {
	Value *string `json:"value,omitempty"`
	Error string  `json:"error,omitempty"`
}
type CheckResponse struct {
	Version string        `json:"version"`
	Variant int           `json:"variant"`
	Data    []CheckResult `json:"data"`
}

func (f Format) Poll(rw io.ReadWriter, key string, timeout time.Duration, limit int) (string, error) {
	var req any = PassiveRequest{Request: key}
	if f == ZBXD {
		req = CheckRequest{"passive checks", []PassiveCheck{{key, max(1, int(timeout.Seconds()))}}}
	}
	if err := (Reply{rw, f}).JSON(req); err != nil {
		return "", err
	}
	body, err := f.Read(rw, limit)
	if err != nil {
		return "", err
	}
	if f == ZBXD {
		var r CheckResponse
		if err = json.Unmarshal(body, &r); err != nil {
			return "", err
		}
		if len(r.Data) != 1 {
			return "", errors.New("invalid passive check response")
		}
		if r.Data[0].Error != "" {
			return "", errors.New(r.Data[0].Error)
		}
		if r.Data[0].Value == nil {
			return "", errors.New("missing passive check value")
		}
		return *r.Data[0].Value, nil
	}
	if IsJSON(body) {
		var r PassiveResponse
		err = json.Unmarshal(body, &r)
		return r.Response, err
	}
	return string(body), nil
}
