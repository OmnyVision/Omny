package agent

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"time"

	"omny.dev/pkg/protocol"
)

// roundTrip отправляет JSON-запрос и читает JSON-ответ (активный протокол).
// Общий транспорт для Scheduler (метрики) и LogCollector (логи).
func roundTrip(addr string, timeout time.Duration, tlsConfig *tls.Config, formatName string, req any, out any) error {
	format, err := protocol.ParseFormat(formatName)
	if err != nil {
		return err
	}
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	// TLS-обёртка (PSK/cert) для активного подключения к серверу.
	if tlsConfig != nil {
		tlsConn := tls.Client(conn, tlsConfig)
		if err := tlsConn.Handshake(); err != nil {
			return err
		}
		conn = tlsConn
	}

	return exchangeMessage(conn, format, req, out)
}

func exchangeMessage(conn io.ReadWriter, format protocol.Format, req, out any) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if d, ok := req.(delivery); ok && d.beforeWrite != nil {
		if err := d.beforeWrite(); err != nil {
			return err
		}
	}
	if err := format.Write(conn, payload); err != nil {
		return err
	}

	limit := int64(1 << 20)
	if _, ok := out.(*protocol.ActiveChecksResponse); ok {
		limit = int64(format.ScheduleReadLimit())
	}
	return readResponse(conn, format, limit, out)
}

func readResponse(r io.Reader, format protocol.Format, limit int64, out any) error {
	b, err := format.Read(r, int(limit))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}
