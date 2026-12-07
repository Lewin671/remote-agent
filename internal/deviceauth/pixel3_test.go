package deviceauth

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func TestUserIOCallbackDoesNotHoldSecurityGate(t *testing.T) {
	for _, readOnly := range []bool{true, false} {
		t.Run(map[bool]string{true: "read-only", false: "accepted-mutation"}[readOnly], func(t *testing.T) {
			chain := newCurrentChain(t)
			path := filepath.Join(t.TempDir(), "endpoint.db")
			endpoint := chain.machineEndpoint(t, path)
			defer endpoint.Close()
			client := chain.clientEndpoint(t)
			defer client.Close()
			body := commandBody(t)
			if readOnly {
				body, _ = proto.Marshal(&pb.Command{Kind: &pb.Command_ListDirectories{ListDirectories: &pb.ListDirectoriesRequest{Path: "/synthetic/blocked"}}})
			}
			now := uint64(time.Now().UnixMilli())
			wire, err := client.Prepare(devicesec.Header{Purpose: devicesec.Command, Kind: 5, Machine: chain.machine.ID, Request: "blocked-io-request", Deadline: now + 60000}, nil, body)
			if err != nil {
				t.Fatal(err)
			}
			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			releaseCallback := func() { releaseOnce.Do(func() { close(release) }) }
			finished := make(chan error, 1)
			callbackDone := make(chan struct{})
			t.Cleanup(func() {
				releaseCallback()
				<-callbackDone
			})
			go func() {
				defer close(callbackDone)
				_, err := endpoint.Accept(wire, nil, now, func(devicesec.Header, []byte) (Completion, error) {
					close(entered)
					<-release
					return Final([]byte("done")), nil
				})
				finished <- err
			}()
			<-entered
			installed := make(chan error, 1)
			go func() { installed <- endpoint.Install(chain.states(), chain.proofs()) }()
			select {
			case err := <-installed:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Install waited for user I/O")
			}
			closed := make(chan error, 1)
			go func() { closed <- endpoint.Close() }()
			select {
			case err := <-closed:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Close waited for user I/O")
			}
			releaseCallback()
			select {
			case err := <-finished:
				if err != nil && !errors.Is(err, ErrOutcomeUnknown) {
					t.Error(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("callback did not finish")
			}
			if !readOnly {
				reopened, err := OpenEndpoint(path)
				if err != nil {
					t.Fatal(err)
				}
				defer reopened.Close()
				_, err = reopened.Accept(wire, nil, now, func(devicesec.Header, []byte) (Completion, error) {
					t.Error("accepted request executed twice")
					return Final(nil), nil
				})
				if err != nil && !errors.Is(err, ErrOutcomeUnknown) {
					t.Fatal(err)
				}
			}
		})
	}
}
