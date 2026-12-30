// Package arr is Vala's only way to the media stack: a client for arr-mcp.
package arr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The tools Vala may call. Nothing that deletes or replaces media is here.
const (
	toolSearch      = "search_media"
	toolDetails     = "get_media_details"
	toolQueue       = "get_queue"
	toolHistory     = "get_history"
	toolOptions     = "get_instance_options"
	toolCalendar    = "get_calendar"
	toolHealth      = "get_stack_health"
	toolDiagnose    = "diagnose_media"
	toolAdd         = "add_media"
	toolMonitoring  = "set_monitoring"
	toolTrigger     = "trigger_search"
	cardsMetaKey    = "arr-mcp/cards"
	uiExtension     = "io.modelcontextprotocol/ui"
	uiExtensionMIME = "text/html;profile=mcp-app"
)

var allowedTools = map[string]bool{
	toolSearch: true, toolDetails: true, toolQueue: true, toolHistory: true,
	toolOptions: true, toolCalendar: true, toolHealth: true, toolDiagnose: true,
	toolAdd: true, toolMonitoring: true, toolTrigger: true,
}

const callTimeout = 30 * time.Second

// ErrUnavailable means arr-mcp could not be reached or did not answer.
var ErrUnavailable = errors.New("arr-mcp is unavailable")

// ErrNotAllowed means the tool is not on the allowlist.
var ErrNotAllowed = errors.New("tool is not on the allowlist")

// ToolError is a refusal or failure reported by arr-mcp itself.
type ToolError struct {
	Tool    string
	Message string
}

func (e *ToolError) Error() string { return fmt.Sprintf("%s: %s", e.Tool, e.Message) }

// PermissionDenied reports whether arr-mcp is not configured to allow the call.
func (e *ToolError) PermissionDenied() bool {
	return strings.Contains(e.Message, "permission denied")
}

// Client calls arr-mcp. It connects on first use and again after a failure.
type Client struct {
	url  string
	http *http.Client

	mu      sync.Mutex
	session *mcp.ClientSession
}

type bearer struct {
	token string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

// New returns a client for the arr-mcp endpoint at url.
func New(url, token string) *Client {
	return &Client{
		url: url,
		http: &http.Client{
			Transport: bearer{token: token, next: http.DefaultTransport},
			// The token must not follow a redirect.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// Close ends the session.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == nil {
		return nil
	}
	err := c.session.Close()
	c.session = nil
	return err
}

func (c *Client) connect(ctx context.Context) (*mcp.ClientSession, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session != nil {
		return c.session, nil
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "vala", Version: "1"}, &mcp.ClientOptions{
		// Without the UI extension arr-mcp leaves out the posters.
		Capabilities: &mcp.ClientCapabilities{Extensions: map[string]any{
			uiExtension: map[string]any{"mimeTypes": []string{uiExtensionMIME}},
		}},
	})
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             c.url,
		HTTPClient:           c.http,
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: connecting: %w", ErrUnavailable, err)
	}
	c.session = session
	return session, nil
}

func (c *Client) drop(s *mcp.ClientSession) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == s {
		c.session = nil
		_ = s.Close()
	}
}

// Ping checks that arr-mcp answers and accepts the token.
func (c *Client) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	s, err := c.connect(ctx)
	if err != nil {
		return err
	}
	if _, err := s.ListTools(ctx, nil); err != nil {
		c.drop(s)
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

// call runs one tool. It decodes the structured result into out with the fences
// removed, and the poster cards into cards when it is not nil.
func (c *Client) call(ctx context.Context, tool string, args map[string]any, out any, cards *[]Card) error {
	if !allowedTools[tool] {
		return fmt.Errorf("%w: %s", ErrNotAllowed, tool)
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	s, err := c.connect(ctx)
	if err != nil {
		return err
	}
	res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		c.drop(s)
		return fmt.Errorf("%w: calling %s: %w", ErrUnavailable, tool, err)
	}
	// Refusals and bad arguments are normal results with text.
	if res.IsError {
		var parts []string
		for _, content := range res.Content {
			if text, ok := content.(*mcp.TextContent); ok {
				parts = append(parts, text.Text)
			}
		}
		return &ToolError{Tool: tool, Message: Unfence(strings.Join(parts, " "))}
	}
	if res.StructuredContent == nil {
		return &ToolError{Tool: tool, Message: "no structured result"}
	}
	if err := decode(res.StructuredContent, out); err != nil {
		return fmt.Errorf("decoding %s: %w", tool, err)
	}
	if cards != nil {
		if raw, ok := res.Meta[cardsMetaKey]; ok {
			var meta struct {
				Items []Card `json:"items"`
			}
			if err := decode(raw, &meta); err != nil {
				return fmt.Errorf("decoding %s cards: %w", tool, err)
			}
			*cards = meta.Items
		}
	}
	return nil
}

func decode(in, out any) error {
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	var generic any
	if err := json.Unmarshal(data, &generic); err != nil {
		return err
	}
	if data, err = json.Marshal(unfenceAll(generic)); err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}
