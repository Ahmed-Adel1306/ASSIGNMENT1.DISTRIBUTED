package common

import "time"

// Event is pushed by the server to a connected client.
type Event struct {
	Kind      string // "system" or "message"
	From      string
	Text      string
	Timestamp time.Time
}

type JoinArgs struct {
	Username     string
	CallbackAddr string
}

type JoinReply struct {
	Welcome string
}

type LeaveArgs struct {
	Username string
}

type SendMessageArgs struct {
	Username string
	Text     string
}

type ListUsersReply struct {
	Users []string
}

type DeliverArgs struct {
	Event Event
}

type Ack struct{}
