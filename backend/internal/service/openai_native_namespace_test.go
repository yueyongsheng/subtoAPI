package service

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	coderws "github.com/coder/websocket"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const browserDeclaration = `{"type":"namespace","name":"mcp__cua_repl","tools":[{"type":"function","name":"js","parameters":{"type":"object"}}]}`
const browserFlatCall = `{"type":"function_call","id":"fc_test","call_id":"call_test","name":"mcp__cua_repl__js","arguments":"{\"literal\":\"mcp__cua_repl__js\"}"}`
const browserFlatResponse = `{"id":"resp_test","status":"completed","output":[` + browserFlatCall + `],"usage":{"input_tokens":17,"output_tokens":3,"total_tokens":20}}`
const browserDiscovery = `{"type":"tool_search_output","execution":"client","status":"completed","call_id":"call_search","tools":[` + browserDeclaration + `]}`

func assertBrowserIdentity(t *testing.T, item gjson.Result) {
	t.Helper()
	require.Equal(t, "mcp__cua_repl", item.Get("namespace").String())
	require.Equal(t, "js", item.Get("name").String())
	require.Equal(t, "call_test", item.Get("call_id").String())
	require.Equal(t, gjson.Get(browserFlatCall, "arguments").String(), item.Get("arguments").String())
}

func browserUpstreamSSE() string {
	return strings.Join([]string{
		`data: {"type":"response.output_item.added","output_index":0,"item":` + browserFlatCall + `}`,
		`data: {"type":"response.function_call_arguments.done","output_index":0,"item_id":"fc_test","name":"mcp__cua_repl__js","arguments":"{}"}`,
		`data: {"type":"response.output_item.done","output_index":0,"item":` + browserFlatCall + `}`,
		`data: {"type":"response.completed","response":` + browserFlatResponse + `}`,
		"data: [DONE]", ""}, "\n\n")
}

func TestNativeNamespaceForward(t *testing.T) {
	for _, route := range []string{"key", "oauth", "key-pass", "oauth-pass"} {
		for _, stream := range []bool{true, false} {
			for _, dynamic := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/stream=%t/dynamic=%t", route, stream, dynamic), func(t *testing.T) {
					tools, input := browserDeclaration, `{"role":"user","content":"test"}`
					if dynamic {
						tools = `{"type":"tool_search","execution":"client"}`
						input += `,{"type":"tool_search_call","call_id":"call_search","execution":"client","arguments":{}},` + browserDiscovery + `,{"type":"function_call","call_id":"call_prev","namespace":"mcp__cua_repl","name":"js","arguments":"{}"},{"type":"function_call_output","call_id":"call_prev","output":"ok"}`
					}
					body := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":%t,"instructions":"test","tools":[%s],"input":[%s]}`, stream, tools, input))
					acc := newOpenAIRejectedFieldTestAccount()
					if strings.HasPrefix(route, "oauth") {
						acc = newOpenAIOAuthNamespaceTestAccount()
						acc.Extra = map[string]any{}
					}
					acc.Extra["openai_passthrough"] = strings.HasSuffix(route, "-pass")
					resp := newOpenAIRejectedFieldTestResponse(http.StatusOK, browserFlatResponse)
					if stream || acc.IsOpenAIOAuthLike() {
						resp = newOpenAIRejectedFieldTestResponse(http.StatusOK, browserUpstreamSSE())
						resp.Header.Set("Content-Type", "text/event-stream")
					}
					up := &httpUpstreamRecorder{resp: resp}
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
					c.Request.Header.Set("User-Agent", "codex_cli_rs/0.169.0")
					result, err := newOpenAIRejectedFieldTestService(up).Forward(context.Background(), c, acc, body)
					require.NoError(t, err)
					require.NotNil(t, result)
					require.EqualValues(t, 17, result.Usage.InputTokens)
					require.EqualValues(t, 3, result.Usage.OutputTokens)
					if dynamic && acc.IsOpenAIApiKey() {
						prev := gjson.GetBytes(up.lastBody, `input.#(call_id=="call_prev")`)
						if route == "key" {
							require.Equal(t, "mcp__cua_repl", gjson.GetBytes(up.lastBody, "tools.1.name").String())
							require.Equal(t, "mcp__cua_repl", prev.Get("namespace").String())
							require.Equal(t, "js", prev.Get("name").String())
						} else {
							require.Equal(t, "mcp__cua_repl__js", prev.Get("name").String())
						}
					}
					if !stream {
						assertBrowserIdentity(t, gjson.GetBytes(rec.Body.Bytes(), "output.0"))
						return
					}
					var seen []string
					for _, line := range strings.Split(rec.Body.String(), "\n") {
						if !strings.HasPrefix(line, "data:") {
							continue
						}
						ev := gjson.Parse(strings.TrimSpace(line[5:]))
						typ := ev.Get("type").String()
						switch typ {
						case "response.output_item.added", "response.output_item.done":
							assertBrowserIdentity(t, ev.Get("item"))
						case "response.function_call_arguments.done":
							require.Equal(t, "js", ev.Get("name").String())
							require.Equal(t, "{}", ev.Get("arguments").String())
						case "response.completed":
							assertBrowserIdentity(t, ev.Get("response.output.0"))
						default:
							continue
						}
						seen = append(seen, typ)
					}
					require.Equal(t, []string{"response.output_item.added", "response.function_call_arguments.done", "response.output_item.done", "response.completed"}, seen)
				})
			}
		}
	}
}

func TestNativeNamespaceBoundaries(t *testing.T) {
	const direct = `{"type":"function","name":"mcp__cua_repl__js"}`
	const collision = `{"type":"namespace","name":"mcp","children":[{"type":"function","name":"cua_repl__js"}]}`
	const flat = `"mcp__cua_repl__js"`
	for _, tc := range []struct {
		name, req string
		match     bool
	}{
		{"absent", `{}`, false},
		{"only history", `{"input":[` + browserFlatCall + `]}`, false},
		{"top level", `{"tools":[` + browserDeclaration + `]}`, true},
		{"repeat", `{"tools":[` + browserDeclaration + `,` + browserDeclaration + `]}`, true},
		{"children", `{"tools":[` + strings.Replace(browserDeclaration, "tools", "children", 1) + `]}`, true},
		{"additional tools", `{"input":[{"type":"additional_tools","tools":[` + browserDeclaration + `]}]}`, true},
		{"successful discovery", `{"input":[` + browserDiscovery + `]}`, true},
		{"legacy discovery", `{"input":[` + strings.Replace(browserDiscovery, `"status":"completed",`, "", 1) + `]}`, true},
		{"failed discovery", `{"input":[` + strings.Replace(browserDiscovery, "completed", "failed", 1) + `]}`, false},
		{"server discovery", `{"input":[` + strings.Replace(browserDiscovery, "client", "server", 1) + `]}`, false},
		{"null status", `{"input":[` + strings.Replace(browserDiscovery, `"completed"`, "null", 1) + `]}`, false},
		{"pending", `{"input":[` + strings.Replace(browserDiscovery, "completed", "in_progress", 1) + `]}`, false},
		{"metadata", `{"metadata":{"tools":[` + browserDeclaration + `]}}`, false},
		{"top collision", `{"tools":[` + direct + `,` + browserDeclaration + `]}`, false},
		{"custom collision", `{"tools":[` + browserDeclaration + `,` + strings.Replace(direct, "function", "custom", 1) + `]}`, false},
		{"dynamic collision", `{"tools":[` + direct + `],"input":[` + browserDiscovery + `]}`, false},
		{"namespace collision", `{"tools":[` + browserDeclaration + `,` + collision + `,` + browserDeclaration + `]}`, false},
		{"nonfunction", `{"tools":[` + strings.Replace(browserDeclaration, "function", "custom", 1) + `]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.True(t, gjson.Valid(tc.req))
			names := nativeNamespacesForRequest([]byte(tc.req), nil)
			result := names.restore([]byte(browserFlatResponse), "")
			if tc.match {
				assertBrowserIdentity(t, gjson.GetBytes(result, "output.0"))
			} else {
				require.Equal(t, browserFlatResponse, string(result))
			}
		})
	}
	names := nativeNamespacesForRequest([]byte(`{"tools":[`+browserDeclaration+`]}`), nil)
	for _, body := range []string{
		strings.Replace(browserFlatResponse, flat, `"js","namespace":"mcp__cua_repl"`, 1),
		strings.Replace(browserFlatResponse, flat, flat+`,"namespace":"other"`, 1),
		strings.Replace(browserFlatResponse, flat, flat+`,"namespace":123`, 1),
		strings.Replace(browserFlatResponse, flat, flat+`,"name":"other"`, 1),
		strings.Replace(browserFlatResponse, flat, `"other__js"`, 1),
		strings.Replace(browserFlatResponse, "function_call", "custom_tool_call", 1),
		strings.Replace(browserFlatResponse, "function_call", "function_call_output", 1),
		`{"type":"error","item":` + browserFlatCall + `}`,
		`{"type":"response.output_text.delta","delta":` + flat + `,"name":` + flat + `}`,
		`{"type":"response.completed","metadata":` + browserFlatCall + `,"response":{"output":[]}}`,
		`{"output":[{"type":"message","content":[` + browserFlatCall + `]}]}`,
		browserFlatResponse + "bad", "[DONE]",
	} {
		raw := []byte(body)
		require.Same(t, &raw[0], &names.restore(raw, "")[0], body)
	}
	for _, typ := range []string{"response.completed", "response.done", "response.incomplete"} {
		raw := `  {"response":{"output":[` + browserFlatCall + `, ` + browserFlatCall + `], "usage":{"tokens":9007199254740993}}, "metadata":` + browserFlatCall + `}  `
		got := names.restore([]byte(raw), typ)
		require.True(t, gjson.ValidBytes(got))
		for _, i := range []string{"0", "1"} {
			assertBrowserIdentity(t, gjson.GetBytes(got, "response.output."+i))
		}
		require.Contains(t, string(got), `"tokens":9007199254740993`)
		require.Equal(t, browserFlatCall, gjson.GetBytes(got, "metadata").Raw)
	}
	for _, typ := range []string{"response.function_call_arguments.delta", "response.function_call_arguments.done"} {
		raw := `  {"name":` + flat + `,"delta":"keep","sequence_number":9007199254740993} `
		require.Equal(t, strings.Replace(raw, flat, `"js"`, 1), string(names.restore([]byte(raw), typ)))
	}
	long := strings.Repeat("long_", 18)
	entry := apicompat.ResponsesNamespaceName{Namespace: long, Name: "js"}
	require.Len(t, entry.FlattenedName(), 64)
	names = nativeNamespacesForRequest([]byte(`{"tools":[`+strings.Replace(browserDeclaration, "mcp__cua_repl", long, 1)+`]}`), nil)
	result := names.restore([]byte(strings.Replace(browserFlatResponse, "mcp__cua_repl__js", entry.FlattenedName(), 1)), "")
	require.Equal(t, long, gjson.GetBytes(result, "output.0.namespace").String())
}

func TestNativeNamespaceRetryAndCompact(t *testing.T) {
	for _, path := range []string{"/v1/responses", "/v1/responses/compact"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		setNativeNamespaceNames(c, nativeNamespacesForRequest([]byte(`{"tools":[`+browserDeclaration+`]}`), nil))
		require.NotEmpty(t, nativeNamespaceNamesFromContext(c))
		tools := "[]"
		if strings.HasSuffix(path, "compact") {
			tools = "[" + browserDeclaration + "]"
		}
		body := []byte(`{"model":"gpt-6.3-astra","stream":false,"tools":` + tools + `,"input":"hi"}`)
		c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		up := &httpUpstreamRecorder{resp: newOpenAIRejectedFieldTestResponse(http.StatusOK, browserFlatResponse)}
		_, err := newOpenAIRejectedFieldTestService(up).Forward(context.Background(), c, newOpenAIRejectedFieldTestAccount(), body)
		require.NoError(t, err)
		require.Empty(t, nativeNamespaceNamesFromContext(c))
	}
	for _, status := range []string{"failed", "in_progress", "cancelled"} {
		req := []byte(`{"input":[` + strings.Replace(browserDiscovery, "completed", status, 1) + `]}`)
		require.False(t, hasOpenAIResponsesNamespaceToolDeclaration(req))
	}
}

func TestNativeNamespaceWSHTTPBridgeReplay(t *testing.T) {
	for _, account := range []*Account{newOpenAIRejectedFieldTestAccount(), newOpenAIOAuthNamespaceTestAccount()} {
		t.Run(account.Type, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
			payload := []byte(`{"type":"response.create","model":"gpt-6.3-astra","tools":[` + browserDeclaration + `],"input":"hi"}`)
			resp := newOpenAIRejectedFieldTestResponse(http.StatusOK, browserUpstreamSSE())
			resp.Header.Set("Content-Type", "text/event-stream")
			svc := newOpenAIRejectedFieldTestService(&httpUpstreamRecorder{resp: resp})
			var seen int
			result, err := svc.proxyOpenAIWSHTTPBridgeTurn(context.Background(), c, account, "test-token", payload, len(payload), "gpt-6.3-astra", "", "", "", "", 1, nil, func(message []byte) error {
				if gjson.GetBytes(message, "type").String() == "response.output_item.done" {
					seen++
					assertBrowserIdentity(t, gjson.GetBytes(message, "item"))
				}
				return nil
			})
			require.NoError(t, err)
			require.Equal(t, 1, seen)
			require.Len(t, result.wsReplayInput, 1)
			assertBrowserIdentity(t, gjson.ParseBytes(result.wsReplayInput[0]))
		})
	}
}

func TestNativeNamespaceWebSocketTurns(t *testing.T) {
	for _, oauth := range []bool{false, true} {
		t.Run(fmt.Sprint("oauth=", oauth), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			up := newStagedPassthroughConn()
			cfg := passthroughLifecycleConfig()
			cfg.Gateway.OpenAIWS.OAuthEnabled = true
			acc := passthroughLifecycleAccount()
			if oauth {
				acc = newOpenAIOAuthNamespaceTestAccount()
				acc.Extra = map[string]any{"openai_oauth_responses_websockets_v2_mode": OpenAIWSIngressModePassthrough}
				acc.Concurrency = 1
			}
			server, _ := startPassthroughLifecycleServer(t, ctx, newPassthroughLifecycleService(cfg, up), acc)
			defer server.Close()
			conn := dialPassthroughLifecycleClientWithPayload(t, server, `{"type":"response.create","model":"gpt-5.1","tools":[`+browserDeclaration+`]}`)
			defer func() { _ = conn.CloseNow() }()
			requirePassthroughUpstreamWrite(t, up, 3*time.Second)
			send := func(frame string) {
				t.Helper()
				require.NoError(t, conn.Write(ctx, coderws.MessageText, []byte(frame)))
				requirePassthroughUpstreamWrite(t, up, 3*time.Second)
			}
			turn := 0
			finish := func(expect bool) {
				t.Helper()
				turn++
				up.Send(fmt.Sprintf(`{"type":"response.completed","response":%s}`, strings.Replace(browserFlatResponse, "resp_test", fmt.Sprintf("resp_%d", turn), 1)))
				msg, err := readPassthroughLifecycleFrame(t, conn, 3*time.Second)
				require.NoError(t, err)
				item := gjson.GetBytes(msg, "response.output.0")
				if expect {
					assertBrowserIdentity(t, item)
				} else {
					require.Equal(t, "mcp__cua_repl__js", item.Get("name").String())
					require.False(t, item.Get("namespace").Exists())
				}
			}
			// The relay deliberately defers client reads until first semantic output.
			up.Send(`{"type":"response.output_item.added","item":` + browserFlatCall + `}`)
			first, err := readPassthroughLifecycleFrame(t, conn, 3*time.Second)
			require.NoError(t, err)
			assertBrowserIdentity(t, gjson.GetBytes(first, "item"))
			send(`{"type":"session.update","session":{"tools":[]}}`)
			finish(true)
			const next = `{"type":"response.create","model":"gpt-5.1"}`
			send(next)
			finish(false)
			send(`{"type":"session.update","session":{"tools":[` + browserDeclaration + `]}}`)
			send(next)
			finish(true)
			send(`{"type":"response.create","model":"gpt-5.1","tools":[]}`)
			finish(false)
			send(next)
			finish(true)
			send(`{"type":"session.update","session":{"tools":[]}}`)
			send(next)
			finish(false)
		})
	}
}

func TestNativeNamespaceForwardWSUpstream(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint("stream=", stream), func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", nil)
			c.Request.Header.Set("User-Agent", "codex_cli_rs/0.169.0")
			cfg := passthroughLifecycleConfig()
			cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = false
			cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
			cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 1
			cfg.Gateway.OpenAIWS.QueueLimitPerConn = 8
			conn := &openAIWSCaptureConn{events: [][]byte{[]byte(`{"type":"response.completed","response":` + browserFlatResponse + `}`)}}
			pool := newOpenAIWSConnPool(cfg)
			defer pool.Close()
			pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: conn})
			svc := newOpenAIRejectedFieldTestService(&httpUpstreamRecorder{})
			svc.cfg = cfg
			svc.cache = &stubGatewayCache{}
			svc.openaiWSResolver = NewOpenAIWSProtocolResolver(cfg)
			svc.openaiWSPool = pool
			account := passthroughLifecycleAccount()
			account.Extra = map[string]any{"responses_websockets_v2_enabled": true}
			body := []byte(fmt.Sprintf(`{"model":"gpt-5.1","stream":%t,"tools":[%s],"input":"hello"}`, stream, browserDeclaration))
			result, err := svc.Forward(context.Background(), c, account, body)
			require.NoError(t, err)
			require.Equal(t, "resp_test", result.RequestID)
			if stream {
				for _, line := range strings.Split(rec.Body.String(), "\n") {
					if strings.HasPrefix(line, "data:") && strings.Contains(line, "response.completed") {
						assertBrowserIdentity(t, gjson.Get(line[5:], "response.output.0"))
						return
					}
				}
				t.Fatal("missing terminal")
			} else {
				assertBrowserIdentity(t, gjson.GetBytes(rec.Body.Bytes(), "output.0"))
			}
		})
	}
}

func TestNativeNamespaceSearchCompatibility(t *testing.T) {
	const search = `{"type":"tool_search","execution":"client"}`
	const call = `{"type":"function_call","id":"fc_probe","call_id":"call_probe","name":"tool_search","arguments":"{\"query\":\"browser\"}"}`
	const reply = `{"id":"resp_search","status":"completed","output":[` + call + `],"usage":{"input_tokens":3,"output_tokens":2}}`
	for _, stream := range []bool{true, false} {
		for _, route := range []string{"compat", "official", "ordinary", "server", "ambiguous"} {
			t.Run(fmt.Sprintf("%s/stream=%t", route, stream), func(t *testing.T) {
				acc := newOpenAIRejectedFieldTestAccount()
				tools := search
				const ordinary = `{"type":"function","name":"tool_search","parameters":{"type":"object"}}`
				switch route {
				case "ordinary":
					tools = ordinary
				case "official":
					acc.Credentials["base_url"] = "https://api.openai.com/v1"
				case "server":
					tools = strings.Replace(search, "client", "server", 1)
				case "ambiguous":
					tools += "," + ordinary
				}
				body := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","input":"find browser","stream":%t,"tools":[%s]}`, stream, tools))
				resp := newOpenAIRejectedFieldTestResponse(http.StatusOK, reply)
				if stream {
					resp = newOpenAIRejectedFieldTestResponse(http.StatusOK, strings.Join([]string{
						`data: {"type":"response.output_item.added","output_index":0,"item":` + call + `}`,
						`data: {"type":"response.function_call_arguments.done","item_id":"fc_probe","output_index":0,"arguments":"{\"query\":\"browser\"}"}`,
						`data: {"type":"response.output_item.done","output_index":0,"item":` + call + `}`,
						`data: {"type":"response.completed","response":` + reply + `}`, "data: [DONE]", ""}, "\n\n"))
					resp.Header.Set("Content-Type", "text/event-stream")
				}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
				up := &httpUpstreamRecorder{resp: resp}
				_, err := newOpenAIRejectedFieldTestService(up).Forward(context.Background(), c, acc, body)
				require.NoError(t, err)
				require.JSONEq(t, "["+tools+"]", gjson.GetBytes(up.lastBody, "tools").Raw)
				check := func(item gjson.Result) {
					t.Helper()
					require.Equal(t, "call_probe", item.Get("call_id").String())
					if route == "compat" {
						require.Equal(t, "tool_search_call", item.Get("type").String())
						require.Equal(t, "client", item.Get("execution").String())
						require.Equal(t, "browser", item.Get("arguments.query").String())
					} else {
						require.Equal(t, "function_call", item.Get("type").String())
						require.Equal(t, "tool_search", item.Get("name").String())
					}
				}
				if !stream {
					check(gjson.GetBytes(rec.Body.Bytes(), "output.0"))
					return
				}
				checked := 0
				for _, line := range strings.Split(rec.Body.String(), "\n") {
					if !strings.HasPrefix(line, "data:") {
						continue
					}
					ev := gjson.Parse(line[5:])
					switch ev.Get("type").String() {
					case "response.output_item.done":
						check(ev.Get("item"))
						checked++
					case "response.completed":
						check(ev.Get("response.output.0"))
						checked++
					case "response.function_call_arguments.done":
						require.NotEqual(t, "compat", route)
					}
				}
				require.Equal(t, 2, checked)
			})
		}
	}
}

func TestNativeNamespacePromoteOnlyNewTools(t *testing.T) {
	const search = `{"type":"tool_search","execution":"client"}`
	for _, tc := range []struct {
		tweak, tool    string
		enable, append bool
	}{
		{browserDiscovery, "", true, true},
		{browserDiscovery, "," + browserDeclaration, true, false},
		{strings.Replace(browserDiscovery, "completed", "failed", 1), "", true, false},
		{strings.Replace(browserDiscovery, "client", "server", 1), "", true, false},
		{browserDiscovery, `,{"type":"function","name":"mcp__cua_repl__js"}`, true, false},
		{browserDiscovery, `,{"type":"custom","name":"tool_search"}`, false, false},
		{strings.Replace(browserDiscovery, `"js"`, `"tool_search"`, 1), "", false, false},
	} {
		raw := []byte(`{"tools":[` + search + tc.tool + `],"input":[` + tc.tweak + `],"number":9007199254740993}`)
		got, ok := prepareNativeClientSearch(raw)
		require.Equal(t, tc.enable, ok)
		if !tc.append {
			require.Equal(t, raw, got)
			continue
		}
		require.JSONEq(t, browserDeclaration, gjson.GetBytes(got, "tools.1").Raw)
		require.Contains(t, string(got), tc.tweak)
		require.Contains(t, string(got), "9007199254740993")
	}
}
