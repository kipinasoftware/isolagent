package proto

import (
	"bufio"
	"io"
	"math"
	"net/http"
)

// MaxRequestHeader caps one request's line and headers, net/http.Server's
// default (DefaultMaxHeaderBytes). Bare http.ReadRequest has no cap, so a
// guest that never ends a line would grow the host's memory without bound.
const MaxRequestHeader = http.DefaultMaxHeaderBytes

// RequestReader reads HTTP requests from a guest stream with each request's
// head limited to MaxRequestHeader. Bodies, and whatever follows a CONNECT,
// read through R without a limit.
type RequestReader struct {
	R  *bufio.Reader
	lr io.LimitedReader
}

// NewRequestReader reads requests from r.
func NewRequestReader(r io.Reader) *RequestReader {
	rr := &RequestReader{lr: io.LimitedReader{R: r, N: math.MaxInt64}}
	rr.R = bufio.NewReader(&rr.lr)
	return rr
}

// ReadRequest reads the next request. A head over the limit is an error.
func (rr *RequestReader) ReadRequest() (*http.Request, error) {
	rr.lr.N = MaxRequestHeader
	req, err := http.ReadRequest(rr.R)
	rr.lr.N = math.MaxInt64
	return req, err
}
