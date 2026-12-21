package service

import (
	"bytes"
	"encoding/json"
	"maps"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// A native upstream can return a flattened name even though the request was
// sent unchanged. Only declarations establish identity. A zero entry reserves
// an ordinary or ambiguous name, regardless of declaration order.
type nativeNamespaceNames map[string]apicompat.ResponsesNamespaceName

func isResponsesNamespaceCarrier(item gjson.Result) bool {
	switch strings.ToLower(strings.TrimSpace(item.Get("type").String())) {
	case "additional_tools":
		return true
	case "tool_search_output":
		if execution := item.Get("execution"); execution.Exists() && execution.String() != "client" {
			return false
		}
		// Same success rule as apicompat.usableResponsesToolSearchOutput.
		status := item.Get("status")
		return !status.Exists() || (status.Type == gjson.String && strings.TrimSpace(status.String()) == "completed")
	}
	return false
}

func (names nativeNamespaceNames) addTools(tools gjson.Result) {
	if !tools.IsArray() {
		return
	}
	tools.ForEach(func(_, tool gjson.Result) bool {
		name := tool.Get("name")
		if name.Type != gjson.String || strings.TrimSpace(name.Str) == "" {
			return true
		}
		switch tool.Get("type").String() {
		case "function", "custom":
			names[strings.Clone(name.Str)] = apicompat.ResponsesNamespaceName{}
		case "namespace":
			children := tool.Get("tools")
			if !children.IsArray() || !children.Get("0").Exists() {
				children = tool.Get("children")
			}
			if !children.IsArray() {
				return true
			}
			ns := strings.Clone(name.Str)
			children.ForEach(func(_, child gjson.Result) bool {
				n := child.Get("name")
				if n.Type != gjson.String || strings.TrimSpace(n.Str) == "" {
					return true
				}
				entry := apicompat.ResponsesNamespaceName{Namespace: ns, Name: strings.Clone(n.Str)}
				flat := entry.FlattenedName()
				prev, exists := names[flat]
				if child.Get("type").String() != "function" || (exists && prev != entry) {
					entry = apicompat.ResponsesNamespaceName{}
				}
				names[flat] = entry
				return true
			})
		}
		return true
	})
}

func nativeNamespacesForRequest(body []byte, session nativeNamespaceNames) nativeNamespaceNames {
	if len(session) == 0 && !bytes.Contains(body, openAIResponsesNamespaceFieldBytes) {
		return nil
	}
	root := parseRawJSONView(body)
	tools := root.Get("tools")
	names := make(nativeNamespaceNames)
	// Explicit tools (including []) supersede session defaults. A discovery
	// augments just this turn and must never mutate the session map.
	if !tools.Exists() && len(session) > 0 {
		names = maps.Clone(session)
	}
	names.addTools(tools)
	if bytes.Contains(body, []byte(`"additional_tools"`)) || bytes.Contains(body, []byte(`"tool_search_output"`)) {
		if input := root.Get("input"); input.IsArray() {
			input.ForEach(func(_, item gjson.Result) bool {
				if isResponsesNamespaceCarrier(item) {
					names.addTools(item.Get("tools"))
				}
				return true
			})
		}
	}
	for _, entry := range names {
		if entry.Namespace != "" {
			return names
		}
	}
	return nil
}

const nativeNamespaceKey = "openai_native_namespace_names"

func setNativeNamespaceNames(c *gin.Context, names nativeNamespaceNames) {
	if c == nil {
		return
	}
	if len(names) == 0 {
		if _, ok := c.Get(nativeNamespaceKey); !ok {
			return
		}
	}
	c.Set(nativeNamespaceKey, names)
}

func nativeNamespaceNamesFromContext(c *gin.Context) nativeNamespaceNames {
	if c == nil {
		return nil
	}
	raw, _ := c.Get(nativeNamespaceKey)
	names, _ := raw.(nativeNamespaceNames)
	return names
}

// Only rewrite protocol nodes. In particular, never walk arguments, metadata,
// echoed tools or messages. Copy untouched spans verbatim, including numbers.
func (names nativeNamespaceNames) restore(payload []byte, eventType string) []byte {
	if len(names) == 0 || !bytes.Contains(payload, []byte(`"name"`)) || !json.Valid(payload) {
		return payload
	}
	root := parseRawJSONView(payload)
	if typ := root.Get("type").String(); typ != "" {
		eventType = typ
	}
	var out []byte
	offset := 0
	patch := func(item gjson.Result, args bool) {
		if !args && item.Get("type").String() != "function_call" {
			return
		}
		name := item.Get("name")
		entry := names[name.Str]
		if name.Type != gjson.String || entry.Namespace == "" {
			return
		}
		if ns := item.Get("namespace"); ns.Exists() && ns.Type != gjson.Null && (ns.Type != gjson.String || strings.TrimSpace(ns.Str) != "") {
			return
		}
		var types, keys, spaces int
		item.ForEach(func(k, _ gjson.Result) bool {
			switch k.String() {
			case "type":
				types++
			case "name":
				keys++
			case "namespace":
				spaces++
			}
			return true
		})
		if types > 1 || keys != 1 || spaces > 1 {
			return
		}
		changed, err := sjson.Set(item.Raw, "name", entry.Name)
		if err == nil && !args {
			changed, err = sjson.Set(changed, "namespace", entry.Namespace)
		}
		if err != nil {
			return
		}
		if out == nil {
			out = make([]byte, 0, len(payload)+32)
		}
		out = append(out, payload[offset:item.Index]...)
		out = append(out, changed...)
		offset = item.Index + len(item.Raw)
	}
	var output gjson.Result
	switch eventType {
	case "response.output_item.added", "response.output_item.done":
		patch(root.Get("item"), false)
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		patch(root, true)
	case "response.completed", "response.done", "response.incomplete":
		output = root.Get("response.output")
	case "", "response":
		output = root.Get("output")
	}
	if output.IsArray() {
		output.ForEach(func(_, item gjson.Result) bool { patch(item, false); return true })
	}
	if out == nil {
		return payload
	}
	return append(out, payload[offset:]...)
}

// Some function-backed API-key relays accept native declarations but ignore
// tools found only in search history. Keep native history and the original
// tools byte-for-byte, appending only new, unambiguous discovered namespaces.
// A normal function named tool_search must never be retyped as client search.
func prepareNativeClientSearch(body []byte) ([]byte, bool) {
	if !bytes.Contains(body, []byte(`"tool_search"`)) {
		return body, false
	}
	root := parseRawJSONView(body)
	tools := root.Get("tools")
	if !tools.IsArray() {
		return body, false
	}
	var clientSearch, conflict bool
	check := func(_, tool gjson.Result) bool {
		if tool.Get("name").String() == "tool_search" {
			conflict = true
		}
		if tool.Get("type").String() == "namespace" {
			for _, field := range []string{"tools", "children"} {
				tool.Get(field).ForEach(func(_, child gjson.Result) bool {
					if child.Get("name").String() == "tool_search" {
						conflict = true
					}
					return !conflict
				})
			}
		}
		return !conflict
	}
	tools.ForEach(func(k, tool gjson.Result) bool {
		if tool.Get("type").String() == "tool_search" {
			if clientSearch || tool.Get("execution").String() != "client" {
				conflict = true
				return false
			}
			clientSearch = true
			return true
		}
		return check(k, tool)
	})
	if !clientSearch || conflict {
		return body, false
	}
	if !bytes.Contains(body, []byte(`"tool_search_output"`)) && !bytes.Contains(body, []byte(`"additional_tools"`)) {
		return body, true
	}
	var discoveries []any
	var additional bool
	if input := root.Get("input"); input.IsArray() {
		input.ForEach(func(_, item gjson.Result) bool {
			if !isResponsesNamespaceCarrier(item) {
				return true
			}
			item.Get("tools").ForEach(check)
			if item.Get("type").String() == "additional_tools" {
				additional = true
				return !conflict
			}
			var discovery map[string]any
			dec := json.NewDecoder(strings.NewReader(item.Raw))
			dec.UseNumber()
			if dec.Decode(&discovery) == nil {
				discoveries = append(discoveries, discovery)
			}
			return !conflict
		})
	}
	if conflict {
		return body, false
	}
	if additional || len(discoveries) == 0 {
		return body, true
	}
	var original []any
	dec := json.NewDecoder(strings.NewReader(tools.Raw))
	dec.UseNumber()
	if dec.Decode(&original) != nil {
		return body, true
	}
	promoted := apicompat.DiscoveredResponsesNamespaces(original, discoveries)
	if len(promoted) == 0 {
		return body, true
	}
	data, err := json.Marshal(promoted)
	if err != nil {
		return body, true
	}
	end := tools.Index + len(tools.Raw) - 1
	result := make([]byte, 0, len(body)+len(data))
	result = append(result, body[:end]...)
	result = append(result, ',')
	result = append(result, data[1:len(data)-1]...)
	result = append(result, body[end:]...)
	return result, true
}
