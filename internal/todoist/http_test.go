package todoist

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/server"
)

// The unit tests call the handlers directly. This one goes through the MCP
// transport, as other containers do: by service name, over a non-loopback address.
func TestMCPOverHTTP(t *testing.T) {
	client, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"results":[{"id":"1","content":"a","due":{"date":"2027-01-01"}}]}`)
	})
	mcpSrv := server.NewMCPServer("todoist-bot", "test", server.WithToolCapabilities(true))
	NewMCPServer(client).RegisterTools(mcpSrv)
	handler := server.NewStreamableHTTPServer(mcpSrv)

	post := func(session, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://todoist-bot:3000/todoist", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey,
			net.Addr(&net.TCPAddr{IP: net.IPv4(172, 18, 0, 5), Port: 3000})))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if session != "" {
			r.Header.Set("Mcp-Session-Id", session)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	for _, version := range []string{"2024-11-05", "2025-06-18", "2025-11-25"} {
		init := post("", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+version+`","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
		if init.Code != http.StatusOK || !strings.Contains(init.Body.String(), version) {
			t.Fatalf("initialize %s: %d %s", version, init.Code, init.Body)
		}
		session := init.Header().Get("Mcp-Session-Id")
		post(session, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
		call := post(session, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_tasks","arguments":{"filter":"today | overdue","limit":50}}}`)
		want := `{\"results\":[{\"content\":\"a\",\"due\":{\"date\":\"2027-01-01\"},\"id\":\"1\"}]}`
		if call.Code != http.StatusOK || !strings.Contains(call.Body.String(), want) {
			t.Errorf("get_tasks %s: %d %s", version, call.Code, call.Body)
		}
		t.Log(call.Body)
	}
}
