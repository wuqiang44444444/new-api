package service

import (
	"context"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"

	"github.com/gin-gonic/gin"
)

// ChannelTPMClient observes only the admitted model call, including SDK
// retries. Keep the shared client and its connection pools unchanged.
func ChannelTPMClient(c *gin.Context, client *http.Client) *http.Client {
	state := pendingChannelTPM(c)
	if state == nil || state.pending == nil {
		return client
	}
	local := *client
	transport := local.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	local.Transport = &channelTPMTransport{transport, state.pending}
	return &local
}

// The plugin may put input in its WebSocket handshake. Gorilla calls GotConn
// after dialing and before writing that handshake, including on proxy paths.
func ChannelTPMWebSocketContext(c *gin.Context) context.Context {
	ctx := c.Request.Context()
	state := pendingChannelTPM(c)
	if state == nil || state.pending == nil {
		return ctx
	}
	admission := state.pending
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { admission.possibleSends.Add(1) },
	})
}

// MarkChannelTPMDispatch covers model input sent over an established socket.
func MarkChannelTPMDispatch(c *gin.Context) {
	if state := pendingChannelTPM(c); state != nil && state.pending != nil {
		state.pending.possibleSends.Add(1)
	}
}

type channelTPMTransport struct {
	http.RoundTripper
	admission *channelTPMAdmission
}

func (t *channelTPMTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Count before entering the transport. A panic, an unknown transport or
	// any previous send (including a transparent retry) must retain capacity.
	t.admission.possibleSends.Add(1)
	base := t.RoundTripper
	if evidence, ok := base.(*apiEvidenceTransport); ok {
		base = evidence.RoundTripper
	}
	switch base.(type) {
	case *http.Transport, *shardedRoundTripper:
	default:
		return t.RoundTripper.RoundTrip(req)
	}
	var connecting, connected atomic.Bool
	trace := &httptrace.ClientTrace{
		GetConn: func(string) { connecting.Store(true) },
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	}
	resp, err := t.RoundTripper.RoundTrip(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	// Standard transports acquire a connection before writing. A failure
	// while acquiring one (e.g. DNS or dial) cannot have sent this request.
	if err != nil && resp == nil && connecting.Load() && !connected.Load() {
		t.admission.possibleSends.Add(-1)
	}
	return resp, err
}
