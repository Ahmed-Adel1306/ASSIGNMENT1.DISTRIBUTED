package main

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/rpc"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"go-rpc-chat/common"
)

type Callback struct {
	events chan<- common.Event
	done   <-chan struct{}
}

func (c *Callback) Deliver(args *common.DeliverArgs, _ *common.Ack) error {
	select {
	case c.events <- args.Event:
		return nil
	case <-c.done:
		return errors.New("client is shutting down")
	}
}

func (c *Callback) Ping(_ *common.Ack, _ *common.Ack) error {
	select {
	case <-c.done:
		return errors.New("client is shutting down")
	default:
		return nil
	}
}

type inputLine struct {
	text string
	err  error
}

func main() {
	serverAddr := "127.0.0.1:9000"
	if len(os.Args) > 1 {
		serverAddr = os.Args[1]
	}

	reader := bufio.NewReader(os.Stdin)
	fmt.Print("Enter username: ")
	username, err := reader.ReadString('\n')
	if err != nil && strings.TrimSpace(username) == "" {
		fmt.Fprintln(os.Stderr, "could not read username:", err)
		os.Exit(1)
	}
	username = strings.TrimSpace(username)
	if username == "" {
		fmt.Fprintln(os.Stderr, "username cannot be empty")
		os.Exit(1)
	}

	callbackListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot start callback listener:", err)
		os.Exit(1)
	}

	events := make(chan common.Event, 256)
	done := make(chan struct{})
	callbackService := &Callback{events: events, done: done}
	callbackRPC := rpc.NewServer()
	if err := callbackRPC.RegisterName("Callback", callbackService); err != nil {
		fmt.Fprintln(os.Stderr, "cannot register callback service:", err)
		os.Exit(1)
	}
	go func() {
		for {
			conn, err := callbackListener.Accept()
			if err != nil {
				return
			}
			go callbackRPC.ServeConn(conn)
		}
	}()

	serverConn, err := net.DialTimeout("tcp", serverAddr, 5*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot connect to server:", err)
		_ = callbackListener.Close()
		os.Exit(1)
	}
	serverRPC := rpc.NewClient(serverConn)

	var joinReply common.JoinReply
	joinArgs := common.JoinArgs{Username: username, CallbackAddr: callbackListener.Addr().String()}
	if err := serverRPC.Call("Chat.Join", &joinArgs, &joinReply); err != nil {
		fmt.Fprintln(os.Stderr, "join failed:", err)
		_ = serverRPC.Close()
		_ = callbackListener.Close()
		os.Exit(1)
	}

	fmt.Println("\n====================================")
	fmt.Println(" Connected to Go RPC Chat")
	fmt.Println("", joinReply.Welcome)
	fmt.Println(" Commands: /users, /quit")
	fmt.Println(" Type a message and press Enter to send.")
	fmt.Println("====================================")

	input := make(chan inputLine)
	go func() {
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			input <- inputLine{text: scanner.Text()}
		}
		if err := scanner.Err(); err != nil {
			input <- inputLine{err: err}
		} else {
			input <- inputLine{err: errors.New("input closed")}
		}
	}()

	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(interrupt)

	running := true
	for running {
		select {
		case event := <-events:
			printEvent(event)
		case line := <-input:
			if line.err != nil {
				fmt.Println("Input closed. Disconnecting...")
				running = false
				continue
			}
			text := strings.TrimSpace(line.text)
			switch text {
			case "":
				continue
			case "/quit", "/exit":
				running = false
			case "/users":
				var reply common.ListUsersReply
				if err := serverRPC.Call("Chat.ListUsers", &common.Ack{}, &reply); err != nil {
					fmt.Println("Could not get users:", err)
				} else {
					fmt.Printf("[ONLINE] %s\n", strings.Join(reply.Users, ", "))
				}
			default:
				args := common.SendMessageArgs{Username: username, Text: text}
				if err := serverRPC.Call("Chat.SendMessage", &args, &common.Ack{}); err != nil {
					fmt.Println("Send failed:", err)
				}
			}
		case <-interrupt:
			fmt.Println("\nCtrl+C received. Disconnecting...")
			running = false
		}
	}

	var ack common.Ack
	_ = serverRPC.Call("Chat.Leave", &common.LeaveArgs{Username: username}, &ack)
	close(done)
	_ = callbackListener.Close()
	_ = serverRPC.Close()
	fmt.Println("Disconnected. Goodbye!")
}

func printEvent(event common.Event) {
	timestamp := event.Timestamp.Format("15:04:05")
	if event.Kind == "message" {
		fmt.Printf("\n[%s] %s: %s\n> ", timestamp, event.From, event.Text)
	} else {
		fmt.Printf("\n[%s] * %s\n> ", timestamp, event.Text)
	}
}
