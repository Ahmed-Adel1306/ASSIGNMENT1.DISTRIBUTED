package main

import (
	"flag"
	"fmt"
	"net"
	"net/rpc"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	addr := flag.String("addr", ":9000", "TCP address for the chat server")
	flag.Parse()

	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot listen on %s: %v\n", *addr, err)
		os.Exit(1)
	}

	chat := NewChatServer()
	rpcServer := rpc.NewServer()
	if err := rpcServer.RegisterName("Chat", chat); err != nil {
		fmt.Fprintln(os.Stderr, "cannot register RPC service:", err)
		os.Exit(1)
	}

	fmt.Println("====================================")
	fmt.Println(" Go RPC Concurrent Chat Server")
	fmt.Println(" Listening on", listener.Addr())
	fmt.Println(" Press Ctrl+C to stop the server")
	fmt.Println("====================================")

	stopped := make(chan os.Signal, 1)
	signal.Notify(stopped, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-stopped
		fmt.Println("\nStopping server...")
		chat.Shutdown()
		_ = listener.Close()
	}()

	for {
		conn, err := listener.Accept()
		if err != nil {
			break
		}
		go rpcServer.ServeConn(conn)
	}
	fmt.Println("Server stopped.")
}
