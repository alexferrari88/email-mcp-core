// Package mail provides bounded IMAP and SMTP operations for one account at a time.
package mail

import (
	"crypto/x509"
	"time"
)

type Endpoint struct {
	Host     string
	Port     int
	TLS      string
	Username string
	Password string
}

type Account struct {
	ID, Address              string
	IMAP, SMTP               Endpoint
	DraftsFolder, SentFolder string
	SaveSent                 bool
}

type Service struct {
	MaxMessageBytes    int
	MaxBodyBytes       int
	MaxAttachmentBytes int
	MaxRecipients      int
	tlsRoots           *x509.CertPool
}

type Folder struct {
	Name string `json:"name"`
	Role string `json:"role,omitempty"`
}

type FoldersResult struct {
	Folders   []Folder `json:"folders"`
	Truncated bool     `json:"truncated,omitempty"`
}

type SearchRequest struct {
	Folder  string `json:"folder,omitempty" jsonschema:"Mailbox name, defaults to INBOX"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	Subject string `json:"subject,omitempty"`
	Text    string `json:"text,omitempty" jsonschema:"Server-side text search"`
	Since   string `json:"since,omitempty" jsonschema:"Arrival date on or after YYYY-MM-DD"`
	Before  string `json:"before,omitempty" jsonschema:"Arrival date before YYYY-MM-DD"`
	Unread  bool   `json:"unread,omitempty"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Page size, defaults to 10, maximum 25"`
	Cursor  string `json:"cursor,omitempty"`
}

type Summary struct {
	ID        string    `json:"id"`
	Subject   string    `json:"subject,omitempty"`
	From      []string  `json:"from,omitempty"`
	Date      time.Time `json:"date,omitzero"`
	Unread    bool      `json:"unread,omitempty"`
	Flagged   bool      `json:"flagged,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
}

type SearchResult struct {
	Messages   []Summary `json:"messages"`
	NextCursor string    `json:"next_cursor,omitempty"`
}

type ReadRequest struct {
	ID     string `json:"id"`
	Format string `json:"format,omitempty" jsonschema:"text (default) or html"`
}

type AttachmentInfo struct {
	Part     int    `json:"part"`
	Filename string `json:"filename,omitempty"`
	Type     string `json:"type"`
}

type Message struct {
	Summary
	ReplyTo     []string         `json:"reply_to,omitempty"`
	To          []string         `json:"to,omitempty"`
	CC          []string         `json:"cc,omitempty"`
	MessageID   string           `json:"message_id,omitempty"`
	Body        string           `json:"body,omitempty"`
	Format      string           `json:"format,omitempty"`
	Attachments []AttachmentInfo `json:"attachments,omitempty"`
}

type AttachmentRequest struct {
	ID   string `json:"id"`
	Part int    `json:"part" jsonschema:"Part number returned by read_email"`
}

type AttachmentResult struct {
	AttachmentInfo
	Size   int    `json:"size"`
	Base64 string `json:"base64"`
}

type ThreadRequest struct {
	ID    string `json:"id"`
	Limit int    `json:"limit,omitempty" jsonschema:"Maximum messages, defaults to 5, maximum 10"`
}

type ThreadResult struct {
	Messages  []Summary `json:"messages"`
	Truncated bool      `json:"truncated,omitempty"`
}

type Compose struct {
	To      []string `json:"to,omitempty"`
	CC      []string `json:"cc,omitempty"`
	BCC     []string `json:"bcc,omitempty"`
	Subject string   `json:"subject"`
	Text    string   `json:"text,omitempty"`
	HTML    string   `json:"html,omitempty"`
}

type DraftResult struct {
	ID        string `json:"id,omitempty"`
	Folder    string `json:"folder"`
	MessageID string `json:"message_id"`
}

type SendResult struct {
	Status    string `json:"status"`
	MessageID string `json:"message_id"`
	Sent      string `json:"sent_copy,omitempty"`
}

type ReplyRequest struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	ReplyAll bool   `json:"reply_all,omitempty"`
}

type ForwardRequest struct {
	ID   string   `json:"id"`
	To   []string `json:"to"`
	Text string   `json:"text,omitempty"`
}

type UpdateRequest struct {
	ID      string `json:"id"`
	Read    *bool  `json:"read,omitempty"`
	Flagged *bool  `json:"flagged,omitempty"`
	MoveTo  string `json:"move_to,omitempty"`
}

type UpdateResult struct {
	Status string `json:"status"`
	ID     string `json:"id,omitempty"`
}
