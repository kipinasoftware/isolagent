package proto

import (
	"io"
	"strconv"
	"strings"
	"testing"
)

// endless is "GET " then 'a' forever, never a newline.
type endless struct{ started bool }

func (e *endless) Read(p []byte) (int, error) {
	n := 0
	if !e.started {
		e.started, n = true, copy(p, "GET ")
	}
	for ; n < len(p); n++ {
		p[n] = 'a'
	}
	return len(p), nil
}

func TestRequestReaderCapsHead(t *testing.T) {
	if _, err := NewRequestReader(&endless{}).ReadRequest(); err == nil {
		t.Fatal("an endless request line was accepted")
	}
	headers := "GET / HTTP/1.1\r\nHost: x\r\n" + strings.Repeat("X-A: b\r\n", MaxRequestHeader/8+1) + "\r\n"
	if _, err := NewRequestReader(strings.NewReader(headers)).ReadRequest(); err == nil {
		t.Fatal("endless headers were accepted")
	}
}

func TestRequestReaderBodyAndNext(t *testing.T) {
	body := strings.Repeat("b", 3*MaxRequestHeader) // bodies aren't capped
	stream := "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body +
		"GET /next HTTP/1.1\r\nHost: x\r\n\r\n"
	rr := NewRequestReader(strings.NewReader(stream))
	req, err := rr.ReadRequest()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(req.Body); err != nil || len(got) != len(body) {
		t.Fatalf("body: %d bytes, %v", len(got), err)
	}
	if req, err = rr.ReadRequest(); err != nil || req.URL.Path != "/next" {
		t.Fatalf("second request: %v, %v", req, err)
	}
}
