// Disposable TCP relay. Stopping this container cuts existing control
// streams and new dials without changing the Server's network interfaces.
package main

import (
	"io"
	"log"
	"net"
	"time"
)

func main() {
	l, err := net.Listen("tcp", ":9091")
	if err != nil {
		log.Fatal(err)
	}
	for {
		c, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go relay(c)
	}
}

func relay(client net.Conn) {
	defer client.Close()
	server, err := net.DialTimeout("tcp", "server-upstream:9091", 3*time.Second)
	if err != nil {
		return
	}
	defer server.Close()
	go func() { io.Copy(server, client); server.Close() }()
	io.Copy(client, server)
}
