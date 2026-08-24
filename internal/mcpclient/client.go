package mcpclient

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

const protocolVersion = "2025-03-26"

type Client struct {
	Endpoint  string
	HTTP      *http.Client
	sessionID string
	protocol  string
	nextID    atomic.Int64
}
type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data,omitempty"`
	} `json:"error,omitempty"`
}
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}
type CallResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text,omitempty"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

func ValidateLoopbackEndpoint(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if parsed.Scheme != "http" {
		return errors.New("LYNX MCP endpoint must use loopback HTTP")
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return errors.New("LYNX MCP endpoint must be loopback-only")
	}
	if parsed.Path != "/mcp" {
		return errors.New("LYNX MCP endpoint path must be /mcp")
	}
	if parsed.Port() == "" {
		return errors.New("LYNX MCP endpoint requires an explicit port")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("LYNX MCP endpoint cannot contain credentials, query, or fragment")
	}
	return nil
}

func (c *Client) Connect(ctx context.Context) error {
	if err := ValidateLoopbackEndpoint(c.Endpoint); err != nil {
		return err
	}
	if c.HTTP == nil {
		c.HTTP = loopbackHTTPClient()
	}
	var result struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := c.request(ctx, "initialize", map[string]any{"protocolVersion": protocolVersion, "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "lynx-project-supervisor", "version": "0.1.0"}}, &result); err != nil {
		return fmt.Errorf("initialize LYNX MCP: %w", err)
	}
	if result.ProtocolVersion == "" {
		return errors.New("LYNX MCP did not negotiate a protocol version")
	}
	c.protocol = result.ProtocolVersion
	return c.notify(ctx, "notifications/initialized", map[string]any{})
}

func loopbackHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(addresses) == 0 {
			return nil, errors.New("LYNX MCP host resolved to no addresses")
		}
		for _, candidate := range addresses {
			if !candidate.IP.IsLoopback() {
				return nil, errors.New("LYNX MCP host resolved outside loopback")
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(addresses[0].IP.String(), port))
	}}
	return &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("LYNX MCP redirects are forbidden")
	}}
}
func (c *Client) Close(ctx context.Context) error {
	if c.sessionID == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.Endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Mcp-Session-Id", c.sessionID)
	if c.protocol != "" {
		req.Header.Set("Mcp-Protocol-Version", c.protocol)
	}
	response, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 && response.StatusCode != http.StatusMethodNotAllowed {
		return fmt.Errorf("close MCP session: HTTP %d", response.StatusCode)
	}
	c.sessionID = ""
	return nil
}
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	var result struct {
		Tools []Tool `json:"tools"`
	}
	if err := c.request(ctx, "tools/list", map[string]any{}, &result); err != nil {
		return nil, err
	}
	return result.Tools, nil
}
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (CallResult, error) {
	var result CallResult
	if err := c.request(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, &result); err != nil {
		return result, err
	}
	if result.IsError {
		return result, fmt.Errorf("LYNX MCP tool %s returned an error: %s", name, firstText(result))
	}
	return result, nil
}
func firstText(result CallResult) string {
	for _, content := range result.Content {
		if content.Type == "text" && content.Text != "" {
			return content.Text
		}
	}
	return "unspecified tool error"
}
func TextJSON(result CallResult, dst any) error {
	for _, content := range result.Content {
		if content.Type == "text" && content.Text != "" {
			if err := json.Unmarshal([]byte(content.Text), dst); err != nil {
				return fmt.Errorf("decode LYNX tool JSON text: %w", err)
			}
			return nil
		}
	}
	return errors.New("LYNX tool response has no JSON text content")
}

// ScopeFingerprint hashes only stable project and board binding fields. LYNX
// version numbers and runtime capability flags are intentionally excluded.
func ScopeFingerprint(domain string, value map[string]any) (string, error) {
	stable := map[string]any{}
	switch domain {
	case "linux":
		for _, key := range []string{"product", "gateway", "transport", "projectId", "mcpName", "deviceId", "chipVendor", "flasherKind", "serialPort", "usbBinding", "adbSerial"} {
			stable[key] = value[key]
		}
		if stable["product"] != "LYNX" || stable["gateway"] != "mcp" || stable["projectId"] == nil || stable["deviceId"] == nil {
			return "", errors.New("LYNX Linux channel has no stable project/device scope")
		}
	case "mcu":
		stable["channelKind"] = value["channelKind"]
		stable["scope"] = value["scope"]
		if stable["channelKind"] != "mcu" || stable["scope"] == nil {
			return "", errors.New("LYNX MCU channel has no stable board scope")
		}
	default:
		return "", fmt.Errorf("unsupported LYNX channel domain %q", domain)
	}
	encoded, err := json.Marshal(stable)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func (c *Client) request(ctx context.Context, method string, params any, dst any) error {
	id := c.nextID.Add(1)
	response, err := c.do(ctx, rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return err
	}
	if response.Error != nil {
		return fmt.Errorf("MCP %s error %d: %s", method, response.Error.Code, response.Error.Message)
	}
	if len(response.Result) == 0 {
		return fmt.Errorf("MCP %s returned no result", method)
	}
	return json.Unmarshal(response.Result, dst)
}
func (c *Client) notify(ctx context.Context, method string, params any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.headers(req)
	response, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 {
		return fmt.Errorf("MCP notification %s: HTTP %d", method, response.StatusCode)
	}
	return nil
}
func (c *Client) do(ctx context.Context, message rpcRequest) (rpcResponse, error) {
	body, err := json.Marshal(message)
	if err != nil {
		return rpcResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, bytes.NewReader(body))
	if err != nil {
		return rpcResponse{}, err
	}
	c.headers(req)
	response, err := c.HTTP.Do(req)
	if err != nil {
		return rpcResponse{}, err
	}
	defer response.Body.Close()
	if session := response.Header.Get("Mcp-Session-Id"); session != "" {
		c.sessionID = session
	}
	if response.StatusCode >= 400 {
		limited, _ := io.ReadAll(io.LimitReader(response.Body, 8192))
		return rpcResponse{}, fmt.Errorf("MCP HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(limited)))
	}
	return decodeResponse(response)
}
func (c *Client) headers(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	version := c.protocol
	if version == "" {
		version = protocolVersion
	}
	req.Header.Set("Mcp-Protocol-Version", version)
	if c.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", c.sessionID)
	}
}
func decodeResponse(response *http.Response) (rpcResponse, error) {
	media := strings.ToLower(strings.Split(response.Header.Get("Content-Type"), ";")[0])
	if media == "text/event-stream" {
		scanner := bufio.NewScanner(io.LimitReader(response.Body, 4<<20))
		scanner.Buffer(make([]byte, 64<<10), 4<<20)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data:") {
				var value rpcResponse
				if err := json.Unmarshal(bytes.TrimSpace([]byte(strings.TrimPrefix(line, "data:"))), &value); err == nil && (value.Result != nil || value.Error != nil) {
					return value, nil
				}
			}
		}
		if err := scanner.Err(); err != nil {
			return rpcResponse{}, err
		}
		return rpcResponse{}, errors.New("MCP SSE stream ended without a response")
	}
	var value rpcResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&value); err != nil {
		return value, err
	}
	return value, nil
}
