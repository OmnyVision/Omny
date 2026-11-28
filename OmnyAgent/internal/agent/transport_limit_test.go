package agent

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"omny.dev/pkg/protocol"
)

func TestResponseLengthIncludesDelimiter(t *testing.T) {
	for _, tc := range []struct {
		line string
		ok   bool
	}{
		{"{}\n", true},
		{"{} \n", false},
		{"{}", false},
	} {
		var out struct{}
		err := readResponse(strings.NewReader(tc.line), protocol.Line, 3, &out)
		if (err == nil) != tc.ok {
			t.Fatalf("line %q: %v", tc.line, err)
		}
	}
}

func TestActiveFramedExchange(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	client.SetDeadline(time.Now().Add(time.Second))
	done := make(chan error, 1)
	go func() {
		b, err := protocol.ZBXD.Read(server, 1<<20)
		var req protocol.AgentDataRequest
		if err == nil {
			err = json.Unmarshal(b, &req)
		}
		if err == nil && len(req.Data) == 1 {
			err = (protocol.Reply{Writer: server, Format: protocol.ZBXD}).JSON(protocol.InfoResponse{Response: "success", BatchID: req.BatchID, Results: []protocol.SampleResult{{SampleID: req.Data[0].SampleID, Status: "stored"}}})
		}
		done <- err
	}()
	var ack protocol.InfoResponse
	err := exchangeMessage(client, protocol.ZBXD, protocol.AgentDataRequest{Request: "agent data", BatchID: "batch", Data: []protocol.AgentData{{SampleID: "sample"}}}, &ack)
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil || ack.BatchID != "batch" || len(ack.Results) != 1 || ack.Results[0].SampleID != "sample" {
		t.Fatal(ack, err)
	}
}
