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
}

// NewServer starts a loopback fixture and closes it when the test completes.
// Address reports the HTTP base port; the SDK connects to its gRPC port +1000.
func NewServer(t *testing.T, content string) *Server {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := lis.Addr().(*net.TCPAddr).Port
	s := &Server{content: content, address: net.JoinHostPort("127.0.0.1", strconv.Itoa(port-1000))}
	server := grpc.NewServer()
	nacosgrpc.RegisterRequestServer(server, s)
	nacosgrpc.RegisterBiRequestStreamServer(server, s)
	done := make(chan error, 1)
	go func() { done <- server.Serve(lis) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-done; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("stop Nacos fixture: %v", err)
		}
	})
	return s
}

// Address is the server address to pass to BLOWBALL_NACOS_SERVER_ADDR.
func (s *Server) Address() string { return s.address }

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
		s.mu.Unlock()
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
	for {
		if _, err := stream.Recv(); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}
