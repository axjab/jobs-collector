package natsdeliver

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeJetStream answers every JetStream API request with reply and records the
// request subjects.
func fakeJetStream(t *testing.T, reply string) (url string, requests func() []string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	var mu sync.Mutex
	var subjects []string
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprint(conn, "INFO {\"server_id\":\"fake\",\"version\":\"2.10.0\",\"headers\":true,\"max_payload\":1048576}\r\n")
		in := bufio.NewReader(conn)
		sid := ""
		for {
			line, err := in.ReadString('\n')
			if err != nil {
				return
			}
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			switch fields[0] {
			case "PING":
				fmt.Fprint(conn, "PONG\r\n")
			case "SUB":
				sid = fields[len(fields)-1]
			case "PUB":
				size, _ := strconv.Atoi(fields[len(fields)-1])
				if _, err := io.CopyN(io.Discard, in, int64(size)+2); err != nil {
					return
				}
				mu.Lock()
				subjects = append(subjects, fields[1])
				mu.Unlock()
				fmt.Fprintf(conn, "MSG %s %s %d\r\n%s\r\n", fields[2], sid, len(reply), reply)
			}
		}
	}()
	return "nats://" + listener.Addr().String(), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), subjects...)
	}
}

func TestCheckStreamNeverCreates(t *testing.T) {
	cases := []struct {
		name    string
		reply   string
		exists  bool
		wantErr string
	}{
		{name: "missing", reply: `{"error":{"code":404,"err_code":10059,"description":"stream not found"}}`},
		{name: "ready", reply: `{"config":{"name":"JOBS","subjects":["jobs.posting.>"]}}`, exists: true},
		{name: "incompatible", reply: `{"config":{"name":"JOBS","subjects":["other.>"]}}`, exists: true, wantErr: "does not include required subject"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url, requests := fakeJetStream(t, tc.reply)
			p := New(Options{URL: url, Stream: "JOBS", SubjectPrefix: "jobs.posting"})
			defer p.Close()
			exists, err := p.CheckStream(context.Background())
			if exists != tc.exists || (err == nil) != (tc.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("CheckStream = %v, %v", exists, err)
			}
			if got := requests(); len(got) != 1 || got[0] != "$JS.API.STREAM.INFO.JOBS" {
				t.Fatalf("requests = %v", got)
			}
		})
	}
}
