// Package mcp speaks JSON-RPC 2.0 over stdio, which is the transport MCP
// clients launch. It holds no state: every call is forwarded to the engine.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"

	"github.com/arashzjahangiri/armature/internal/engine"
)

// defaultProtocolVersion is used when a client does not name one.
const defaultProtocolVersion = "2024-11-05"

// serverVersion is reported in the initialize handshake.
const serverVersion = "0.1.0"

// JSON-RPC error codes, from the specification.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Server serves one workspace over stdio.
type Server struct {
	engine  *engine.Engine
	tools   []Tool
	byName  map[string]*Tool
	writeMu sync.Mutex
	out     *json.Encoder
	logger  *log.Logger

	// ready closes once the first index has finished. Tool calls wait on it so
	// initialize can answer immediately on a large workspace.
	ready     chan struct{}
	readyOnce sync.Once
	indexErr  error
}

// NewServer wires a server to an engine.
func NewServer(e *engine.Engine, logger *log.Logger) *Server {
	s := &Server{
		engine: e,
		tools:  tools(),
		byName: map[string]*Tool{},
		logger: logger,
		ready:  make(chan struct{}),
	}
	for i := range s.tools {
		tool := &s.tools[i]
		s.byName[tool.Name] = tool
		// Aliases resolve but are not advertised in tools/list.
		for _, alias := range tool.Aliases {
			s.byName[alias] = tool
		}
	}
	return s
}

// Serve reads newline-delimited JSON-RPC messages until the input closes.
// Indexing starts immediately in the background; the first tool call blocks
// until it finishes.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	s.out = json.NewEncoder(out)
	go s.indexInBackground()

	reader := bufio.NewReaderSize(in, 1<<20)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			s.handleLine(bytes.TrimSpace(line))
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

func (s *Server) indexInBackground() {
	report, err := s.engine.Index()
	s.indexErr = err
	if err != nil {
		s.logger.Printf("index failed: %v", err)
	} else {
		s.logger.Printf("indexed %s: %d files, %d nodes, %d edges in %dms",
			report.Root, report.Files, report.Nodes, report.Edges, report.ElapsedMS)
	}
	s.readyOnce.Do(func() { close(s.ready) })
}

func (s *Server) handleLine(line []byte) {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		s.writeError(nil, codeParseError, "invalid JSON")
		return
	}
	if req.Method == "" {
		s.writeError(req.ID, codeInvalidRequest, "missing method")
		return
	}

	result, rpcErr := s.dispatch(req)
	// A request without an id is a notification: acknowledged by silence.
	if len(req.ID) == 0 {
		return
	}
	if rpcErr != nil {
		s.writeError(req.ID, rpcErr.Code, rpcErr.Message)
		return
	}
	s.write(response{JSONRPC: "2.0", ID: req.ID, Result: result})
}

func (s *Server) dispatch(req request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		return s.initialize(req.Params), nil
	case "notifications/initialized", "initialized", "notifications/cancelled":
		return nil, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.tools}, nil
	case "tools/call":
		return s.callTool(req.Params)
	case "resources/list":
		return map[string]any{"resources": []any{}}, nil
	case "prompts/list":
		return map[string]any{"prompts": []any{}}, nil
	case "shutdown":
		return map[string]any{}, nil
	default:
		return nil, &rpcError{Code: codeMethodNotFound, Message: "unknown method: " + req.Method}
	}
}

func (s *Server) initialize(params json.RawMessage) any {
	requested := defaultProtocolVersion
	var decoded struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(params) > 0 && json.Unmarshal(params, &decoded) == nil && decoded.ProtocolVersion != "" {
		requested = decoded.ProtocolVersion
	}

	return map[string]any{
		"protocolVersion": requested,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": "armature", "version": serverVersion},
		"instructions": "Call armature_get_context first with a plain-language task description. " +
			"It returns skeletonized files where untargeted bodies are [armature:fold:<id>] markers; " +
			"pass an id to armature_expand_fold to read one. Check `coverage` before treating the packet " +
			"as complete, and follow `next_actions`.",
	}
}

func (s *Server) callTool(params json.RawMessage) (any, *rpcError) {
	var call struct {
		Name      string `json:"name"`
		Arguments args   `json:"arguments"`
	}
	if err := json.Unmarshal(params, &call); err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: "invalid tool call parameters"}
	}

	tool, ok := s.byName[call.Name]
	if !ok {
		return nil, &rpcError{Code: codeMethodNotFound, Message: "unknown tool: " + call.Name}
	}

	<-s.ready
	if s.indexErr != nil {
		return toolError(fmt.Sprintf("the workspace could not be indexed: %v", s.indexErr)), nil
	}

	if call.Arguments == nil {
		call.Arguments = args{}
	}
	result, err := tool.Handle(s.engine, call.Arguments)
	if err != nil {
		return toolError(err.Error()), nil
	}

	payload, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return nil, &rpcError{Code: codeInternalError, Message: "could not encode result"}
	}
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": string(payload)}},
	}, nil
}

// toolError reports a tool-level failure inside a successful RPC, which is how
// MCP expects a tool to say "that did not work" without killing the session.
func toolError(message string) any {
	return map[string]any{
		"isError": true,
		"content": []any{map[string]any{"type": "text", "text": message}},
	}
}

func (s *Server) write(msg response) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.out.Encode(msg); err != nil {
		s.logger.Printf("write failed: %v", err)
	}
}

func (s *Server) writeError(id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	s.write(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}})
}
