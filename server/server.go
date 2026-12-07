package main

import (
	"errors"
	"fmt"
	"net"
	"net/rpc"
	"sort"
	"strings"
	"sync"
	"time"

	"go-rpc-chat/common"
)

const callbackTimeout = 5 * time.Second

type session struct {
	username string
	conn     net.Conn
	callback *rpc.Client
	queue    chan common.Event
	done     chan struct{}
	once     sync.Once
}

type ChatServer struct {
	mu       sync.Mutex
	users    map[string]*session
	stopping bool
}

func NewChatServer() *ChatServer {
	return &ChatServer{users: make(map[string]*session)}
}

func validUsername(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 24 {
		return false
	}
	for _, r := range name {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			return false
		}
	}
	return true
}

func (s *ChatServer) Join(args *common.JoinArgs, reply *common.JoinReply) error {
	name := strings.TrimSpace(args.Username)
	if !validUsername(name) {
		return errors.New("username must be 1-24 characters with no spaces")
	}
	if args.CallbackAddr == "" {
		return errors.New("missing callback address")
	}

	conn, err := net.DialTimeout("tcp", args.CallbackAddr, 3*time.Second)
	if err != nil {
		return fmt.Errorf("cannot connect to client callback: %w", err)
	}
	callback := rpc.NewClient(conn)
	clientSession := &session{
		username: name,
		conn:     conn,
		callback: callback,
		queue:    make(chan common.Event, 128),
		done:     make(chan struct{}),
	}

	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		callback.Close()
		return errors.New("server is shutting down")
	}
	if _, exists := s.users[name]; exists {
		s.mu.Unlock()
		callback.Close()
		return errors.New("username is already in use")
	}
	s.users[name] = clientSession
	recipients := s.otherSessionsLocked(name)
	s.mu.Unlock()

	go s.runSession(clientSession)
	joinEvent := common.Event{Kind: "system", From: "SERVER", Text: name + " joined the chat", Timestamp: time.Now()}
	for _, recipient := range recipients {
		s.enqueue(recipient, joinEvent)
	}
	reply.Welcome = "Connected as " + name
	fmt.Printf("[JOIN] %s (%s)\n", name, args.CallbackAddr)
	return nil
}

func (s *ChatServer) SendMessage(args *common.SendMessageArgs, _ *common.Ack) error {
	text := strings.TrimSpace(args.Text)
	if text == "" {
		return errors.New("message cannot be empty")
	}
	if len(text) > 2000 {
		return errors.New("message is too long (maximum 2000 characters)")
	}

	s.mu.Lock()
	sender, exists := s.users[args.Username]
	if !exists || sender == nil {
		s.mu.Unlock()
		return errors.New("you are not connected")
	}
	recipients := s.otherSessionsLocked(args.Username)
	s.mu.Unlock()

	event := common.Event{Kind: "message", From: args.Username, Text: text, Timestamp: time.Now()}
	for _, recipient := range recipients {
		s.enqueue(recipient, event)
	}
	fmt.Printf("[MESSAGE] %s: %s\n", args.Username, text)
	return nil
}

func (s *ChatServer) ListUsers(_ *common.Ack, reply *common.ListUsersReply) error {
	s.mu.Lock()
	reply.Users = make([]string, 0, len(s.users))
	for name := range s.users {
		reply.Users = append(reply.Users, name)
	}
	s.mu.Unlock()
	sort.Strings(reply.Users)
	return nil
}

func (s *ChatServer) Leave(args *common.LeaveArgs, _ *common.Ack) error {
	s.removeSession(args.Username, "left the chat")
	return nil
}

func (s *ChatServer) otherSessionsLocked(except string) []*session {
	result := make([]*session, 0, len(s.users))
	for name, current := range s.users {
		if name != except {
			result = append(result, current)
		}
	}
	return result
}

func (s *ChatServer) enqueue(target *session, event common.Event) {
	select {
	case <-target.done:
		return
	case target.queue <- event:
	}
}

func (s *ChatServer) runSession(current *session) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-current.done:
			return
		case event := <-current.queue:
			if err := s.callClient(current, "Callback.Deliver", &common.DeliverArgs{Event: event}); err != nil {
				fmt.Printf("[DISCONNECT] %s: callback failed: %v\n", current.username, err)
				s.removeSession(current.username, "disconnected unexpectedly")
				return
			}
		case <-ticker.C:
			if err := s.callClient(current, "Callback.Ping", &common.Ack{}); err != nil {
				fmt.Printf("[DISCONNECT] %s: heartbeat failed: %v\n", current.username, err)
				s.removeSession(current.username, "disconnected unexpectedly")
				return
			}
		}
	}
}

func (s *ChatServer) callClient(current *session, method string, args interface{}) error {
	_ = current.conn.SetDeadline(time.Now().Add(callbackTimeout))
	var reply common.Ack
	err := current.callback.Call(method, args, &reply)
	_ = current.conn.SetDeadline(time.Time{})
	return err
}

func (s *ChatServer) removeSession(username, reason string) {
	s.mu.Lock()
	current, exists := s.users[username]
	if !exists {
		s.mu.Unlock()
		return
	}
	delete(s.users, username)
	recipients := s.otherSessionsLocked(username)
	current.once.Do(func() { close(current.done) })
	_ = current.callback.Close()
	s.mu.Unlock()

	fmt.Printf("[LEAVE] %s (%s)\n", username, reason)
	event := common.Event{Kind: "system", From: "SERVER", Text: username + " " + reason, Timestamp: time.Now()}
	for _, recipient := range recipients {
		s.enqueue(recipient, event)
	}
}

func (s *ChatServer) Shutdown() {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	s.stopping = true
	all := make([]*session, 0, len(s.users))
	for _, current := range s.users {
		all = append(all, current)
	}
	s.mu.Unlock()

	shutdownEvent := common.Event{Kind: "system", From: "SERVER", Text: "Server is shutting down", Timestamp: time.Now()}
	for _, current := range all {
		s.enqueue(current, shutdownEvent)
	}
	time.Sleep(300 * time.Millisecond)
	for _, current := range all {
		s.removeSession(current.username, "disconnected because server stopped")
	}
}
