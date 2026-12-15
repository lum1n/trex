// Command sockproxy forwards a Unix socket to another, for testing how
// TRex survives dropped connections. SIGUSR1 cuts every open connection
// without a WebSocket close frame, as a network drop or a laptop sleep does.
//
//	sockproxy LISTEN.sock TARGET.sock
package main

import (
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: sockproxy LISTEN.sock TARGET.sock")
	}
	listen, target := os.Args[1], os.Args[2]
	os.Remove(listen)
	ln, err := net.Listen("unix", listen)
	if err != nil {
		log.Fatal(err)
	}
	var mu sync.Mutex
	conns := map[net.Conn]bool{}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGUSR1)
	go func() {
		for range sig {
			mu.Lock()
			log.Printf("dropping %d connections", len(conns))
			for c := range conns {
				c.Close()
			}
			conns = map[net.Conn]bool{}
			mu.Unlock()
		}
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		u, err := net.Dial("unix", target)
		if err != nil {
			c.Close()
			continue
		}
		mu.Lock()
		conns[c], conns[u] = true, true
		mu.Unlock()
		go func() { io.Copy(u, c); u.Close() }()
		go func() { io.Copy(c, u); c.Close() }()
	}
}
