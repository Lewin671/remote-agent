package server

import (
	"math"
	"mime"
	"net/http"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
)

const (
	// Bound stalled unary writes without charging time spent waiting for a daemon.
	rpcResponseWriteTimeout = 30 * time.Second
	// Ciphertext history, session listings and images need more time on slow links.
	largeRPCResponseWriteTimeout = 60 * time.Second
)

// isLargeResponseRPC classifies procedures whose responses can be megabytes
// (event pages, images, session listings, or full security chains). They share
// the large write deadline and the large RPC concurrency pool even when their
// request body is tiny.
func isLargeResponseRPC(procedure string) bool {
	switch procedure {
	case remoteagentv1connect.ClientServiceGetEventsProcedure,
		remoteagentv1connect.ClientServiceGetImageProcedure,
		remoteagentv1connect.ClientServiceListRemoteSessionsProcedure,
		remoteagentv1connect.RecoveryServiceGetRecoveryContextProcedure:
		return true
	default:
		return false
	}
}

func rpcWriteTimeout(procedure string, normal, large time.Duration) time.Duration {
	if isLargeResponseRPC(procedure) {
		return large
	}
	return normal
}

// Connect serializes unary responses after its interceptor returns. Start
// the deadline at the first response write, and never extend it on progress.
// net/http clears it after finishing the HTTP/1 response or HTTP/2 stream.
type rpcResponseWriter struct {
	http.ResponseWriter
	timeout time.Duration
	started bool
}

func (w *rpcResponseWriter) start() {
	if !w.started {
		w.started = true
		_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(w.timeout))
	}
}

func (w *rpcResponseWriter) WriteHeader(status int) {
	w.start()
	w.ResponseWriter.WriteHeader(status)
}

func (w *rpcResponseWriter) Write(p []byte) (int, error) {
	w.start()
	return w.ResponseWriter.Write(p)
}

func (w *rpcResponseWriter) FlushError() error {
	w.start()
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *rpcResponseWriter) Flush() { _ = w.FlushError() }

func (w *rpcResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Binary image envelopes are already incompressible. Disable only response
// compression for Connect protobuf downloads; request gzip decoding and all
// other codecs/transports keep Connect's defaults.
func clientServiceHandler(svc *clientService, opts ...connect.HandlerOption) (string, http.Handler) {
	path, normal := remoteagentv1connect.NewClientServiceHandler(svc, opts...)
	imageOpts := append([]connect.HandlerOption{}, opts...)
	imageOpts = append(imageOpts,
		connect.WithSchema(pb.File_remoteagent_v1_relay_proto.Services().ByName("ClientService").Methods().ByName("GetImage")),
		connect.WithCompressMinBytes(math.MaxInt))
	binaryImage := connect.NewUnaryHandler(remoteagentv1connect.ClientServiceGetImageProcedure, svc.GetImage, imageOpts...)
	return path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		binary := contentType == "application/proto"
		if r.Method == http.MethodGet {
			binary = r.URL.Query().Get("encoding") == "proto"
		}
		if r.URL.Path == remoteagentv1connect.ClientServiceGetImageProcedure && binary {
			binaryImage.ServeHTTP(w, r)
			return
		}
		normal.ServeHTTP(w, r)
	})
}
