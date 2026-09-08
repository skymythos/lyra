package biz

import (
	"encoding/base64"
	"testing"
)

func TestNormalizeChatAttachmentsValidatesDecodedBytesAndMagic(t *testing.T) {
	pdf := []byte("%PDF-1.7\n")
	got, err := normalizeChatAttachments([]*Attachment{{
		Filename: "sample.pdf", MIMEType: "application/pdf", Representation: "native",
		Encoding: "base64", Data: base64.StdEncoding.EncodeToString(pdf), SizeBytes: len(pdf),
	}})
	if err != nil || len(got) != 1 || got[0].SizeBytes != len(pdf) {
		t.Fatalf("normalize = %#v, %v", got, err)
	}
	if _, err := normalizeChatAttachments([]*Attachment{{
		Filename: "fake.pdf", MIMEType: "application/pdf", Representation: "native",
		Encoding: "base64", Data: base64.StdEncoding.EncodeToString([]byte("not a pdf")),
	}}); err == nil {
		t.Fatal("MIME mismatch error = nil")
	}
}

func TestChatAttachmentTotalIncludesHistoryAndCurrentMessage(t *testing.T) {
	attachment := func(size int) *Attachment {
		return &Attachment{
			Filename: "text.txt", MIMEType: "text/plain", SourceMIMEType: "text/plain",
			Representation: "extracted_text", Encoding: "base64", Data: base64.StdEncoding.EncodeToString(make([]byte, size)), SizeBytes: size,
		}
	}
	current, err := normalizeChatAttachments([]*Attachment{attachment(7 * 1024 * 1024)})
	if err != nil {
		t.Fatalf("normalize current: %v", err)
	}
	history, err := normalizeChatHistory([]*Message{{Role: "user", Content: "prior", Attachments: []*Attachment{attachment(6 * 1024 * 1024)}}})
	if err != nil {
		t.Fatalf("normalize history: %v", err)
	}
	if got := attachmentBytes(&Message{Attachments: current}) + attachmentBytesInMessages(history); got <= maxAttachmentTotal {
		t.Fatalf("combined bytes = %d, want over %d", got, maxAttachmentTotal)
	}
}
