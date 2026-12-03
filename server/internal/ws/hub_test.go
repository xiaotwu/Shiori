package ws

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/xiaotwu/shiori/server/internal/model"
)

// peer is one live socket: the hub-side Client and the browser-side conn.
type peer struct {
	client *Client
	remote *websocket.Conn
}

// connect opens a real WebSocket pair through httptest so the hub's
// connection handling runs exactly as it does in the API.
func connect(t *testing.T, hub *Hub) peer {
	t.Helper()
	serverSide := make(chan *websocket.Conn, 1)
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		serverSide <- conn
	}))
	t.Cleanup(srv.Close)
	remote, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { remote.Close() })
	conn := <-serverSide
	t.Cleanup(func() { conn.Close() })
	client := NewClient(hub, conn, &model.User{ID: uuid.New()})
	if !hub.Register(client) {
		t.Fatal("hub refused a registration before shutdown")
	}
	return peer{client: client, remote: remote}
}

func runHub(t *testing.T) *Hub {
	t.Helper()
	hub := NewHub()
	ctx, cancel := context.WithCancel(context.Background())
	go hub.Run(ctx)
	t.Cleanup(func() {
		cancel()
		<-hub.done
	})
	return hub
}

func expectQueued(t *testing.T, p peer, want string) {
	t.Helper()
	select {
	case got := <-p.client.send:
		if string(got) != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("no message queued, want %q", want)
	}
}

func expectNothingQueued(t *testing.T, p peer) {
	t.Helper()
	select {
	case got := <-p.client.send:
		t.Fatalf("unexpected message %q", got)
	case <-time.After(100 * time.Millisecond):
	}
}

// expectClosed waits until the browser side sees the connection end and
// returns the close error, if any.
func expectClosed(t *testing.T, p peer) error {
	t.Helper()
	_ = p.remote.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		if _, _, err := p.remote.ReadMessage(); err != nil {
			var netErr interface{ Timeout() bool }
			if errors.As(err, &netErr) && netErr.Timeout() {
				t.Fatal("connection stayed open")
			}
			return err
		}
	}
}

func TestBroadcastReachesRoomExceptSender(t *testing.T) {
	hub := runHub(t)
	sender, member, outsider := connect(t, hub), connect(t, hub), connect(t, hub)
	hub.JoinRoom(sender.client, "board-a")
	hub.JoinRoom(member.client, "board-a")
	hub.JoinRoom(outsider.client, "board-b")

	hub.Broadcast("board-a", []byte("edit"), sender.client)
	expectQueued(t, member, "edit")
	expectNothingQueued(t, sender)
	expectNothingQueued(t, outsider)
}

func TestJoinRoomMovesClientAndDropsEmptyRoom(t *testing.T) {
	hub := runHub(t)
	p := connect(t, hub)
	hub.JoinRoom(p.client, "board-a")
	hub.JoinRoom(p.client, "board-b")

	if clients := hub.GetRoomClients("board-a"); clients != nil {
		t.Fatalf("old room still lists %d clients", len(clients))
	}
	if clients := hub.GetRoomClients("board-b"); len(clients) != 1 || clients[0] != p.client {
		t.Fatalf("new room lists %v", clients)
	}
	if p.client.roomID != "board-b" {
		t.Fatalf("client roomID = %q", p.client.roomID)
	}

	hub.LeaveRoom(p.client)
	if clients := hub.GetRoomClients("board-b"); clients != nil {
		t.Fatalf("room kept %d clients after leave", len(clients))
	}
}

func TestUnregisterClosesQueueOnce(t *testing.T) {
	hub := runHub(t)
	p := connect(t, hub)
	hub.JoinRoom(p.client, "board-a")

	hub.Unregister(p.client)
	if _, open := <-p.client.send; open {
		t.Fatal("send queue still open after unregister")
	}
	hub.Unregister(p.client) // a second call must not close the queue again
	if clients := hub.GetRoomClients("board-a"); clients != nil {
		t.Fatalf("room kept %d clients after unregister", len(clients))
	}
}

func TestAccessChangeClosesOnlyThatRoom(t *testing.T) {
	hub := runHub(t)
	revoked, kept := connect(t, hub), connect(t, hub)
	hub.JoinRoom(revoked.client, "board-a")
	hub.JoinRoom(kept.client, "board-b")

	hub.NotifyAccessChanged("board-a")
	expectClosed(t, revoked)

	hub.Broadcast("board-b", []byte("still here"), nil)
	expectQueued(t, kept, "still here")
}

func TestSlowClientIsDisconnected(t *testing.T) {
	hub := runHub(t)
	slow, fast := connect(t, hub), connect(t, hub)
	hub.JoinRoom(slow.client, "board-a")
	hub.JoinRoom(fast.client, "board-a")
	for len(slow.client.send) < cap(slow.client.send) {
		slow.client.send <- []byte("backlog")
	}

	hub.Broadcast("board-a", []byte("next"), nil)
	expectQueued(t, fast, "next")
	expectClosed(t, slow)
}

func TestCloseConnectionsRefusesNewClientsAndSignalsRestart(t *testing.T) {
	hub := runHub(t)
	p := connect(t, hub)

	hub.CloseConnections()
	err := expectClosed(t, p)
	if !websocket.IsCloseError(err, websocket.CloseServiceRestart) {
		t.Fatalf("expected a service-restart close frame, got %v", err)
	}
	if hub.Register(NewClient(hub, nil, &model.User{ID: uuid.New()})) {
		t.Fatal("hub accepted a client while shutting down")
	}
}
