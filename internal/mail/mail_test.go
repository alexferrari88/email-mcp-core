package mail

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/emersion/go-imap/v2"
)

func TestMIMEParsing(t *testing.T) {
	for _, tc := range []struct {
		name, raw     string
		wantBody      string
		wantTruncated bool
	}{
		{"HTML", "Content-Type: text/html; charset=utf-8\r\n\r\n<html><head><title>Hidden</title></head><body><p>Bonjour &amp; welcome</p><script>hidden</script><img src=\"https://example.test/never-fetch\"><p>Second paragraph</p></body></html>", "Bonjour & welcome\nSecond paragraph", false},
		{"malformed header", "Content-Type: multipart/mixed\r\nmalformed\r\n", "", true},
		{"unterminated multipart", "Content-Type: multipart/mixed; boundary=broken\r\n\r\n--broken\r\nContent-Type: text/plain\r\n\r\nRecovered", "Recovered", true},
		{"unknown charset", "Content-Type: text/plain; charset=not-a-charset\r\n\r\nReadable ASCII", "Readable ASCII", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := mimeContents{bodyLimit: 700}
			content.parse([]byte(tc.raw))
			body := content.plain
			if body == "" {
				body = htmlText(content.html)
			}
			if strings.TrimSpace(body) != tc.wantBody || content.truncated != tc.wantTruncated {
				t.Fatalf("MIME: body %q, truncated %t", body, content.truncated)
			}
		})
	}
}

func TestTextAttachmentReturnsOriginalBytes(t *testing.T) {
	input := "Content-Type: text/plain; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\nContent-Disposition: attachment; filename=notes.txt\r\n\r\nCaf=E9"
	content := mimeContents{wantPart: 1, attachmentLimit: 100}
	content.parse([]byte(input))
	want := base64.StdEncoding.EncodeToString([]byte("Caf\xe9"))
	if content.attachment == nil || content.attachment.Base64 != want || content.attachment.Size != 4 {
		t.Fatalf("attachment bytes: %+v %v", content.attachment, content.attachmentError)
	}
}

func TestHeaderInjectionAndRecipientLimits(t *testing.T) {
	account := Account{Address: fixtureUser}
	service := Service{MaxRecipients: 2}
	for _, tc := range []struct {
		name    string
		compose Compose
	}{
		{"subject", Compose{To: []string{"mail@example.test"}, Subject: "reply\r\nBcc: other@example.test", Text: "body"}},
		{"address", Compose{To: []string{"mail@example.test\r\nRcpt to:other@example.test"}, Text: "body"}},
		{"encoded display name", Compose{To: []string{"=?UTF-8?B?DQo=?= <mail@example.test>"}, Text: "body"}},
		{"recipient count", Compose{To: []string{"mail@example.test", "two@example.test"}, BCC: []string{"three@example.test"}, Text: "body"}},
		{"unsupported quoted envelope", Compose{To: []string{`"mail,more"@example.test`}, Text: "body"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := service.prepare(account, tc.compose, replyHeaders{}, false); err == nil {
				t.Fatal("invalid message accepted")
			}
		})
	}
	prepared, err := service.prepare(account, Compose{BCC: []string{"hidden@example.test"}, Text: "body"}, replyHeaders{}, false)
	if err != nil || len(prepared.recipients) != 1 || strings.Contains(string(prepared.raw), "hidden@example.test") {
		t.Fatalf("BCC-only compose: %v", err)
	}
}

func TestNewestUIDsUsesBoundedRanges(t *testing.T) {
	set := imap.UIDSet{{Start: 1, Stop: ^imap.UID(0)}}
	result := newestUIDs(set, 2)
	if len(result) != 2 || result[0] != ^imap.UID(0) || result[1] != ^imap.UID(0)-1 {
		t.Fatalf("bounded search: %v", result)
	}
}

func FuzzMessageKey(f *testing.F) {
	account := Account{ID: "fixture", Address: "user@example.test"}
	key := messageKey{Scope: accountScope(account), Folder: "Ébauches", Validity: 32, UID: 400}
	f.Add(key.encode())
	f.Add("v1.invalid")
	f.Add("")
	f.Fuzz(func(t *testing.T, input string) {
		value, err := decodeKey(input, account)
		if err != nil {
			return
		}
		if next, err := decodeKey(value.encode(), account); err != nil || next != value {
			t.Fatalf("identifier round trip: %+v %v", next, err)
		}
	})
}

func FuzzMIME(f *testing.F) {
	f.Add([]byte(plainMail))
	f.Add([]byte(multipartMail))
	f.Add([]byte("Content-Type: multipart/mixed; boundary=fixture\r\n\r\n--fixture"))
	f.Fuzz(func(t *testing.T, input []byte) {
		if len(input) > 64<<10 {
			return
		}
		content := mimeContents{bodyLimit: 100}
		content.parse(input)
		if len(content.plain) > 100 || len(content.html) > 400 || len(content.attachments) > maxAttachmentList {
			t.Fatal("MIME response exceeded output limits")
		}
		htmlText(content.html)
	})
}
