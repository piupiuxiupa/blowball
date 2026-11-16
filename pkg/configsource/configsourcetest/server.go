// Package configsourcetest provides an in-process Nacos protocol fixture for
// configuration-source and service startup tests. It has no external dependencies.
package configsourcetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"

	nacosgrpc "github.com/nacos-group/nacos-sdk-go/v2/api/grpc"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/anypb"
)

// Request records a remote configuration query without exposing SDK types.
type Request struct {
	DataID    string `json:"dataId"`
	Group     string `json:"group"`
	Namespace string `json:"tenant"`
}

// Server implements the subset of Nacos v2 gRPC used by startup configuration.
type Server struct {
	nacosgrpc.UnimplementedRequestServer
	nacosgrpc.UnimplementedBiRequestStreamServer
	mu           sync.Mutex
	content      string
	errorCode    int
	message      string
	blockQueries bool
	requests     []Request
	address      string
	authHandler  http.Handler
	authRequests int
	dropStream   chan struct{}
	checkStarted chan struct{}
	checkRelease chan struct{}
	checkStopped chan struct{}
	checks       int
	streams      int
}

// NewServer starts a loopback fixture and closes it when the test completes.
// Address reports the HTTP base port; the SDK connects to its gRPC port +1000.
func NewServer(t *testing.T, content string) *Server {
	t.Helper()
	var lis, authLis net.Listener
	for range 20 {
		var err error
		authLis, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := authLis.Addr().(*net.TCPAddr).Port + 1000
		if port <= 65535 {
			lis, err = net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
			if err == nil {
				break
			}
		}
		if err := authLis.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if lis == nil {
		t.Fatal("could not reserve Nacos HTTP/gRPC port pair")
	}
	s := &Server{content: content, address: authLis.Addr().String()}
	authServer := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.authRequests++
		handler := s.authHandler
		s.mu.Unlock()
		if handler == nil {
			http.Error(w, "authentication not configured in fixture", http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r)
	})}
	authDone := make(chan error, 1)
	go func() { authDone <- authServer.Serve(authLis) }()
	server := grpc.NewServer()
	nacosgrpc.RegisterRequestServer(server, s)
	nacosgrpc.RegisterBiRequestStreamServer(server, s)
	done := make(chan error, 1)
	go func() { done <- server.Serve(lis) }()
	t.Cleanup(func() {
		server.Stop()
		if err := authServer.Close(); err != nil {
			t.Errorf("stop Nacos authentication fixture: %v", err)
		}
		if err := <-authDone; err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("serve Nacos authentication fixture: %v", err)
		}
		if err := <-done; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("stop Nacos fixture: %v", err)
		}
	})
	return s
}

// Address is the server address to pass to BLOWBALL_NACOS_SERVER_ADDR.
func (s *Server) Address() string { return s.address }

// SetAuthHandler controls the SDK HTTP authentication response.
func (s *Server) SetAuthHandler(handler http.Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.authHandler = handler
}

// AuthenticationRequests returns the number of HTTP requests received.
func (s *Server) AuthenticationRequests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authRequests
}

// HoldReconnectDuringQuery drops the initial stream and holds the reconnect's
// server check until shutdown cancels it or the test releases it.
func (s *Server) HoldReconnectDuringQuery() (<-chan struct{}, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropStream = make(chan struct{})
	s.checkStarted = make(chan struct{})
	s.checkRelease = make(chan struct{})
	s.checkStopped = make(chan struct{})
	return s.checkStopped, sync.OnceFunc(func() { close(s.checkRelease) })
}

// ActiveStreams counts fixture transports still owned by an SDK client.
func (s *Server) ActiveStreams() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams
}

// SetContent changes the next fetched version; no push notification is sent.
func (s *Server) SetContent(content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.content = content
}

// SetFailure makes subsequent configuration queries return a server error.
func (s *Server) SetFailure(code int, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.errorCode, s.message = code, message
}

// BlockQueries makes configuration requests wait for their deadline.
func (s *Server) BlockQueries() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blockQueries = true
}

// Queries returns a copy of configuration requests received so far.
func (s *Server) Queries() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Request handles server checks and full configuration queries.
func (s *Server) Request(ctx context.Context, request *nacosgrpc.Payload) (*nacosgrpc.Payload, error) {
	kind := request.GetMetadata().GetType()
	body := map[string]any{"resultCode": 200, "errorCode": 0}
	switch kind {
	case "ServerCheckRequest":
		s.mu.Lock()
		s.checks++
		hold := s.checkStarted != nil && s.checks > 1
		s.mu.Unlock()
		if hold {
			close(s.checkStarted)
			defer close(s.checkStopped)
			select {
			case <-s.checkRelease:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		body["connectionId"] = "startup-config-test"
	case "ConfigQueryRequest":
		var query Request
		if err := json.Unmarshal(request.GetBody().GetValue(), &query); err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.requests = append(s.requests, query)
		body["content"] = s.content
		if s.errorCode != 0 {
			body["resultCode"], body["errorCode"], body["message"] = 500, s.errorCode, s.message
		}
		block := s.blockQueries
		dropStream, checkStarted := s.dropStream, s.checkStarted
		s.mu.Unlock()
		if checkStarted != nil {
			close(dropStream)
			select {
			case <-checkStarted:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if block {
			<-ctx.Done()
			return nil, ctx.Err()
		}
	case "HealthCheckRequest":
	default:
		return nil, fmt.Errorf("unexpected Nacos request %q", kind)
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &nacosgrpc.Payload{
		Metadata: &nacosgrpc.Metadata{Type: kind[:len(kind)-len("Request")] + "Response"},
		Body:     &anypb.Any{Value: data},
	}, nil
}

// RequestBiStream receives the SDK connection setup without registering a listener.
func (s *Server) RequestBiStream(stream grpc.BidiStreamingServer[nacosgrpc.Payload, nacosgrpc.Payload]) error {
	s.mu.Lock()
	s.streams++
	drop := s.dropStream
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.streams--
		s.mu.Unlock()
	}()
	if drop != nil {
		if _, err := stream.Recv(); err != nil {
			return err
		}
		select {
		case <-drop:
			return nil
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}
	for {
		if _, err := stream.Recv(); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}
