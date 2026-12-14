package event

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/idgen"
)

const settlementDeadLetterSubject = "settlement.dead_letter"

func TestNATSHandlerSettlementAfterShutdownCancellation(t *testing.T) {
	envelope := Envelope{EventID: idgen.NewID(), Source: "aero-id", SourceRegion: "local",
		EventType: "projection.snapshot", SchemaVersion: 1, AggregateType: "projection",
		AggregateID: "account", AggregateVersion: 1, TenantID: "tenant", OccurredAt: time.Now().UTC(),
		Payload: map[string]any{"fixture": true}}
	payload, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		delivery     int
		cancelBefore bool
		cancelDuring bool
		handlerErr   error
		want         []string
	}{
		{name: "already stopped", delivery: 2, cancelBefore: true},
		{name: "interrupted final attempt stays unsettled", delivery: 2, cancelDuring: true, handlerErr: context.Canceled},
		{name: "interrupted retry stays unsettled", delivery: 1, cancelDuring: true, handlerErr: context.Canceled},
		{name: "successful result acknowledges", delivery: 2, cancelDuring: true, want: []string{"+ACK"}},
		{name: "normal retry", delivery: 1, handlerErr: errors.New("transient fixture failure"), want: []string{"-NAK"}},
		{name: "real final retry exhaustion", delivery: 2, handlerErr: errors.New("transient fixture failure"), want: []string{"retry_exhausted", "+TERM"}},
		{name: "genuine deterministic rejection", delivery: 1, handlerErr: apperr.BadRequest("event.invalid_projection", "invalid projection"),
			want: []string{"handler_rejected", "+TERM"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, publications := startSettlementNATSPipe(t)
			bus := &NATSBus{conn: conn, cfg: NATSConfig{MaxRedeliveries: 2, AckWait: time.Second, DeadLetterSubject: settlementDeadLetterSubject}}
			sub, err := conn.SubscribeSync("settlement.event")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelBefore {
				cancel()
			}
			reply := fmt.Sprintf("$JS.ACK.stream.consumer.%d.1.1.1.0", tc.delivery)
			called := false
			bus.handleMessage(ctx, &nats.Msg{Sub: sub, Reply: reply, Subject: "settlement.event", Data: payload},
				func(context.Context, *Envelope) error {
					called = true
					if tc.cancelDuring {
						cancel()
					}
					return tc.handlerErr
				})
			if called == tc.cancelBefore {
				t.Fatalf("handler called=%t after initial cancellation=%t", called, tc.cancelBefore)
			}
			// The pipe records the wire publishes before replying to Flush's PING.
			if err := conn.FlushTimeout(time.Second); err != nil {
				t.Fatal(err)
			}
			var got []string
			for len(publications) > 0 {
				publication := <-publications
				switch publication.subject {
				case reply:
					got = append(got, string(publication.payload))
				case settlementDeadLetterSubject:
					var record deadLetterRecord
					if err := json.Unmarshal(publication.payload, &record); err != nil {
						t.Fatal(err)
					}
					got = append(got, record.Reason)
				default:
					t.Fatalf("unexpected subject %q", publication.subject)
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("settlement=%v, want %v", got, tc.want)
			}
		})
	}
}

type settlementNATSDialer struct{ client net.Conn }

func (d settlementNATSDialer) Dial(string, string) (net.Conn, error) {
	return d.client, nil
}

type settlementNATSPublish struct {
	subject string
	payload []byte
}

func startSettlementNATSPipe(t *testing.T) (*nats.Conn, <-chan settlementNATSPublish) {
	t.Helper()
	client, server := net.Pipe()
	publications := make(chan settlementNATSPublish, 16)
	done := make(chan error, 1)
	go func() { done <- serveSettlementNATSPipe(server, publications) }()
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
		if err := <-done; err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("fixture NATS protocol: %v", err)
		}
	})
	conn, err := nats.Connect("nats://settlement-fixture.invalid:4222",
		nats.SetCustomDialer(settlementNATSDialer{client: client}), nats.Timeout(time.Second), nats.NoReconnect())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	return conn, publications
}

func serveSettlementNATSPipe(conn net.Conn, publications chan<- settlementNATSPublish) error {
	defer conn.Close()
	if _, err := io.WriteString(conn, "INFO {\"server_id\":\"settlement-fixture\",\"proto\":1,\"max_payload\":1048576}\r\n"); err != nil {
		return err
	}
	reader := bufio.NewReader(conn)
	subs := map[string]string{}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "CONNECT", "PONG", "UNSUB":
		case "PING":
			if _, err := io.WriteString(conn, "PONG\r\n"); err != nil {
				return err
			}
		case "SUB":
			subs[fields[1]] = fields[len(fields)-1]
		case "PUB":
			if err := captureSettlementNATSPublish(conn, reader, fields, subs, publications); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unexpected NATS protocol command %q", fields[0])
		}
	}
}

func captureSettlementNATSPublish(conn net.Conn, reader *bufio.Reader, fields []string,
	subs map[string]string, publications chan<- settlementNATSPublish) error {
	size, err := strconv.Atoi(fields[len(fields)-1])
	if err != nil || size < 0 || size > 1<<20 {
		return errors.New("invalid NATS fixture payload size")
	}
	frame := make([]byte, size+2)
	if _, err := io.ReadFull(reader, frame); err != nil {
		return err
	}
	select {
	case publications <- settlementNATSPublish{subject: fields[1], payload: frame[:size]}:
	default:
		return errors.New("too many NATS fixture publications")
	}
	if fields[1] != settlementDeadLetterSubject || len(fields) != 4 {
		return nil
	}
	inbox := fields[2]
	for pattern, sid := range subs {
		if pattern == inbox || (strings.HasSuffix(pattern, ".*") && strings.HasPrefix(inbox, strings.TrimSuffix(pattern, "*"))) {
			const ack = `{"stream":"stream","seq":1}`
			_, err := fmt.Fprintf(conn, "MSG %s %s %d\r\n%s\r\n", inbox, sid, len(ack), ack)
			return err
		}
	}
	return errors.New("NATS fixture did not see a JetStream publish inbox")
}
