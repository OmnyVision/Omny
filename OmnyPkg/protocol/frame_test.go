package protocol

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestFrameWire(t *testing.T) {
	for _, body := range [][]byte{nil, []byte("x\ny\n"), bytes.Repeat([]byte("x"), 1<<20)} {
		var w bytes.Buffer
		if err := ZBXD.Write(&w, body); err != nil {
			t.Fatal(err)
		}
		h := w.Bytes()[:13]
		if string(h[:5]) != "ZBXD\x01" || binary.LittleEndian.Uint64(h[5:]) != uint64(len(body)) {
			t.Fatal(h)
		}
		r := bufio.NewReader(iotest.OneByteReader(&w))
		format, err := Detect(r)
		if err != nil || format != ZBXD {
			t.Fatal(format, err)
		}
		got, err := format.Read(r, len(body))
		if err != nil || !bytes.Equal(got, body) {
			t.Fatal(len(got), err)
		}
	}
	for _, wire := range []string{"ZBXD\x01", "ZBXD\x03\x00\x00\x00\x00\x00\x00\x00\x00", "ZBXD\x01\x00\x00\x00\x00\x01\x00\x00\x00", "ZBXD\x01\x02\x00\x00\x00\x00\x00\x00\x00x"} {
		if _, err := ZBXD.Read(bytes.NewBufferString(wire), 10); err == nil {
			t.Fatal("invalid frame accepted")
		}
	}
	if _, err := ZBXD.Read(bytes.NewBufferString("ZBXD\x01\xff\xff\xff\xff\x00\x00\x00\x00"), 32); !errors.Is(err, ErrMessageSize) {
		t.Fatal(err)
	}
	for _, msg := range []string{"x\n", "Z\n", "ZBX.key\r\n", "{}\n"} {
		r := bufio.NewReader(bytes.NewBufferString(msg))
		f, err := Detect(r)
		if f != Line || err != nil {
			t.Fatal(f, err)
		}
		b, err := f.Read(r, len(msg))
		if err != nil || string(b) != DecodePlainResponse([]byte(msg)) {
			t.Fatal(string(b), err)
		}
	}
}

func TestIncompleteFrameDeadline(t *testing.T) {
	r, w := net.Pipe()
	defer r.Close()
	defer w.Close()
	r.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	go w.Write([]byte("ZBXD\x01"))
	_, err := ZBXD.Read(r, 100)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatal(err)
	}
}

func TestScheduleWireLimit(t *testing.T) {
	for _, f := range []Format{Line, ZBXD} {
		t.Run(string(f), func(t *testing.T) {
			var wire bytes.Buffer
			reply := Reply{Writer: &wire, Format: f}
			schedule := ActiveChecksResponse{Response: "success", Data: []ActiveCheckItem{{}}}
			if err := reply.JSON(schedule); err != nil {
				t.Fatal(err)
			}
			schedule.Data[0].Key = strings.Repeat("a", MaxScheduleWireBytes-wire.Len())
			wire.Reset()
			if err := reply.JSON(&schedule); err != nil {
				t.Fatal(err)
			}
			if wire.Len() != MaxScheduleWireBytes {
				t.Fatal(wire.Len())
			}
			if _, err := f.Read(&wire, f.ScheduleReadLimit()); err != nil {
				t.Fatal(err)
			}
			schedule.Data[0].Key += "a"
			if err := reply.JSON(schedule); err != nil {
				t.Fatal(err)
			}
			b, err := f.Read(&wire, f.ScheduleReadLimit())
			var result InfoResponse
			if err != nil || json.Unmarshal(b, &result) != nil || result.Response != "failed" {
				t.Fatalf("oversized schedule: %s, %v", result.Response, err)
			}
		})
	}
}

func TestDetectHonorsReadDeadline(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	server.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	go client.Write([]byte("ZBX"))
	_, err := Detect(bufio.NewReader(server))
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatal(err)
	}
}
