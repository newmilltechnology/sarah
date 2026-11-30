//go:build !assembly || m_messaging

package coreclient

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// The secure messaging staff calls (/v1/messaging/...). The server mounts
// them when it carries the messaging module; when it does not, they answer
// 404. Subjects and bodies are customer content: the window shows them and
// keeps them nowhere.

// Conversation is a message thread with one customer.
type Conversation struct {
	ID            string     `json:"id"`
	CustomerID    string     `json:"customer_id"`
	Subject       string     `json:"subject"`
	Status        string     `json:"status"`
	CreatedByKind string     `json:"created_by_kind"`
	CreatedAt     time.Time  `json:"created_at"`
	LastMessageAt time.Time  `json:"last_message_at"`
	LastSeq       int        `json:"last_seq"`
	Unread        bool       `json:"unread"`
	ClosedAt      *time.Time `json:"closed_at,omitempty"`
}

// MessageAttachment is a file declared on a message.
type MessageAttachment struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Status      string `json:"status"`
	UploadID    string `json:"upload_id,omitempty"`
}

// Message is one message in a conversation. Author is "staff" or
// "customer".
type Message struct {
	ID          string              `json:"id"`
	Seq         int                 `json:"seq"`
	Author      string              `json:"author"`
	AuthorID    string              `json:"author_id"`
	Body        string              `json:"body"`
	CreatedAt   time.Time           `json:"created_at"`
	Attachments []MessageAttachment `json:"attachments"`
}

// Conversations lists conversations; status is "open", "closed" or "" for
// both, customerID narrows to one customer or "" for all.
func (c *Client) Conversations(ctx context.Context, status, customerID string) ([]Conversation, error) {
	q := url.Values{}
	if status != "" {
		q.Set("status", status)
	}
	if customerID != "" {
		q.Set("customer_id", customerID)
	}
	route := "/v1/messaging/conversations"
	if len(q) > 0 {
		route += "?" + q.Encode()
	}
	var out struct {
		Conversations []Conversation `json:"conversations"`
	}
	return out.Conversations, c.call(ctx, http.MethodGet, route, nil, nil, &out)
}

// Conversation reads one conversation with its messages, in order.
func (c *Client) Conversation(ctx context.Context, id string) (Conversation, []Message, error) {
	var out struct {
		Conversation Conversation `json:"conversation"`
		Messages     []Message    `json:"messages"`
	}
	err := c.call(ctx, http.MethodGet, "/v1/messaging/conversations/"+url.PathEscape(id), nil, nil, &out)
	return out.Conversation, out.Messages, err
}

// StartConversation starts a conversation with a customer and returns it.
func (c *Client) StartConversation(ctx context.Context, customerID, subject, body string) (Conversation, error) {
	in := map[string]string{"customer_id": customerID, "subject": subject, "body": body}
	var out struct {
		Conversation Conversation `json:"conversation"`
	}
	return out.Conversation, c.call(ctx, http.MethodPost, "/v1/messaging/conversations", in, nil, &out)
}

// SendMessage adds a staff message; it reopens a closed conversation.
func (c *Client) SendMessage(ctx context.Context, conversationID, body string) (Message, error) {
	var out struct {
		Message Message `json:"message"`
	}
	return out.Message, c.call(ctx, http.MethodPost, "/v1/messaging/conversations/"+url.PathEscape(conversationID)+"/messages",
		map[string]string{"body": body}, nil, &out)
}

// MarkConversationRead moves the caller's read mark to seq.
func (c *Client) MarkConversationRead(ctx context.Context, conversationID string, seq int) error {
	return c.call(ctx, http.MethodPost, "/v1/messaging/conversations/"+url.PathEscape(conversationID)+"/read",
		map[string]int{"seq": seq}, nil, nil)
}

// SetConversationOpen closes (open false) or reopens a conversation.
func (c *Client) SetConversationOpen(ctx context.Context, conversationID string, open bool) error {
	action := "/close"
	if open {
		action = "/reopen"
	}
	return c.call(ctx, http.MethodPost, "/v1/messaging/conversations/"+url.PathEscape(conversationID)+action, nil, nil, nil)
}

// UnreadConversations counts the conversations with a customer message the
// caller has not read.
func (c *Client) UnreadConversations(ctx context.Context) (int, error) {
	var out struct {
		Count int `json:"count"`
	}
	return out.Count, c.call(ctx, http.MethodGet, "/v1/messaging/unread", nil, nil, &out)
}
