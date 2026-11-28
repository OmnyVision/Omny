package model

import (
	"crypto/rand"
	"fmt"

	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/proxy/v1"
)

type Value struct {
	ItemID      uint64 `json:"itemid"`
	SampleID    string `json:"sample_id"`
	Key         string `json:"key"`
	Value       string `json:"value"`
	Clock       int64  `json:"clock"`
	NS          int64  `json:"ns"`
	LastLogSize int64  `json:"lastlogsize,omitempty"`
	Mtime       int64  `json:"mtime,omitempty"`
	LogEventID  int32  `json:"logeventid,omitempty"`
	Severity    int32  `json:"severity,omitempty"`
	Source      string `json:"source,omitempty"`
	Timestamp   int64  `json:"timestamp,omitempty"`
}

type Entry struct {
	Log      *protocol.LogEntry `json:"log,omitempty"`
	Host     string             `json:"host"`
	HostID   uint64             `json:"hostid"`
	ConfigID string             `json:"config_id"`
	Enqueued int64              `json:"enqueued"`
	Value    Value              `json:"sample"`
}

func UUID(b [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func NewID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return UUID(b)
}

func (e Entry) Fragment(batch string) *pb.ProxyData {
	if l := e.Log; l != nil {
		return &pb.ProxyData{Host: e.Host, Hostid: e.HostID, ConfigId: e.ConfigID, BatchId: batch, Logs: []*pb.ProxyLog{{SampleId: l.SampleID, Clock: l.Clock, Ns: l.NS, Source: l.Source, Severity: l.Severity, Message: l.Message}}}
	}
	v := e.Value
	value := &pb.ProxyValue{
		Itemid: v.ItemID, SampleId: v.SampleID, Key: v.Key, Value: v.Value,
		Clock: v.Clock, Ns: v.NS, Lastlogsize: v.LastLogSize, Mtime: v.Mtime,
		Logeventid: v.LogEventID, Severity: v.Severity, Source: v.Source, Timestamp: v.Timestamp,
	}
	return &pb.ProxyData{Host: e.Host, Hostid: e.HostID, ConfigId: e.ConfigID, BatchId: batch, Values: []*pb.ProxyValue{value}}
}
