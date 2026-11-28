package snmptrap

import (
	"context"
	"net"
	"sync/atomic"

	"github.com/gosnmp/gosnmp"
	"github.com/rs/zerolog"
)

// Handler обрабатывает принятый SNMP-трап.
type Handler func(packet *gosnmp.SnmpPacket, addr *net.UDPAddr)

type Receiver struct {
	addr    string
	log     zerolog.Logger
	handler Handler
	running atomic.Bool
}

// Running сообщает, запущен ли приёмник SNMP-трапов.
func (r *Receiver) Running() bool { return r.running.Load() }

func New(addr string, log zerolog.Logger, handler Handler) *Receiver {
	return &Receiver{addr: addr, log: log, handler: handler}
}

// Run запускает прослушивание SNMP-трапов и завершается по отмене ctx.
// При отмене ctx UDP-сокет закрывается корректно.
func (r *Receiver) Run(ctx context.Context) error {
	tl := gosnmp.NewTrapListener()
	tl.OnNewTrap = r.onTrap
	tl.Params = &gosnmp.GoSNMP{Transport: "udp"}

	errCh := make(chan error, 1)
	go func() {
		r.log.Info().Str("addr", r.addr).Msg("snmp trap receiver started")
		errCh <- tl.Listen(r.addr)
	}()

	select {
	case err := <-errCh:
		return err
	case <-tl.Listening():
	}
	r.running.Store(true)
	defer r.running.Store(false)

	select {
	case <-ctx.Done():
		tl.Close()
		return <-errCh
	case err := <-errCh:
		return err
	}
}

func (r *Receiver) onTrap(packet *gosnmp.SnmpPacket, addr *net.UDPAddr) {
	if r.handler != nil {
		r.handler(packet, addr)
	}
}
