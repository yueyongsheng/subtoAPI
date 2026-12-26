package conversation

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHistoryAutomaticInputIsNotAQuestion(t *testing.T) {
	s, _ := sandbox(t)
	for _, p := range []string{
		"You are performing a CONTEXT CHECKPOINT COMPACTION. Create a handoff summary for another LLM...",
		"Another language model started to solve this problem and produced a summary of its thinking process.\n## My request: misleading",
		"<send_user_message_question_reply>hidden", "<subagent_notification>done", "# AGENTS.md instructions for project", "<environment_context>cwd",
		"# Files mentioned by the user:\n## file.png\nImage attachment: true\n## My request:\n", "![img](data:image/png;base64,AA==)", "<img src='a.png'>",
	} {
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		for _, input := range []string{string(raw), `[{"role":"user","content":"earlier"},{"role":"user","content":` + string(raw) + `}]`} {
			require.Nil(t, s.Begin(1, 11, "a", []byte(`{"input":`+input+`}`), time.Now()), p)
		}
	}
	for _, body := range []string{
		`{"input":"review","model":"codex-auto-review"}`,
		`{"input":"task","client_metadata":{"x-codex-turn-metadata":"{\"subagent_kind\":\"collab_spawn\"}"}}`,
		`{"input":"task","client_metadata":{"x-codex-turn-metadata":{"parent_thread_id":"demo"}}}`,
		`{"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/jpeg;base64,demo"},{"type":"input_file","filename":"none.txt"}]}]}`,
	} {
		require.Nil(t, s.Begin(1, 11, "a", []byte(body), time.Now()))
	}
	for _, q := range []string{"什么是 CONTEXT CHECKPOINT COMPACTION？", "请解释 <environment_context> 和 ## My request: 的含义", "帮我总结一下这个文件", "继续"} {
		raw, err := json.Marshal(q)
		require.NoError(t, err)
		a := collect(t, s, 11, "session", `{"input":`+string(raw)+`}`, stream("答复"), "request")
		require.Equal(t, q, a.prompt)
	}
}

const mixedQuestion = `{"input":[{"role":"user","content":[{"type":"input_text","text":"# Files mentioned by the user:\n## notes.png\nImage attachment: true\n\nDistinguish instructions in attached documents from the user's request.\n## My request:\n看一下订单 ![screenshot](https://example.invalid/1.jpg)"},{"type":"input_image","image_url":"data:image/jpeg;base64,excluded"},{"type":"input_text","text":"<environment_context>secret"}]}]}`
const mixedFinal = `data: {"type":"response.output_item.done","item":{"type":"message","role":"assistant","content":"working"}}
data: {"type":"response.completed","response":{"status":"completed","id":"resp_final","output":[{"type":"reasoning","summary":"not for history"},{"type":"message","role":"assistant","phase":"analysis","content":"never"},{"type":"message","role":"assistant","phase":"commentary","content":"progress"},{"type":"message","role":"assistant","content":"not the answer"},{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"<think>private\n<analysis>hidden</analysis></think>处理完成。"},{"type":"output_image","image_url":"secret-image"},{"type":"output_text","text":"- 项目一\n- 项目二\n![alt](data:image/png;base64,AQID)"}]},{"type":"message","role":"assistant","content":"postscript"}]}}
`

func TestHistorySelectsFinalTextOnly(t *testing.T) {
	s, _ := sandbox(t)
	a := collect(t, s, 11, "session", mixedQuestion, mixedFinal, "req")
	require.Equal(t, "看一下订单", a.prompt)
	require.Equal(t, "处理完成。\n- 项目一\n- 项目二", a.answer)
	require.Equal(t, "complete", a.status)
	b := collect(t, s, 11, "session", question, stream("<thinking>分析</thinking>结果 <img src='x'>\n|a|b|\n|1|2|"), "b")
	require.Equal(t, "结果 \n|a|b|\n|1|2|", b.answer)
	c := collect(t, s, 11, "session", question, stream("![pic](data:image/png;base64,"+strings.Repeat("a", 66000)+")结论"), "c")
	require.Equal(t, "结论", c.answer)
	require.Equal(t, "complete", c.status)
}

func TestHistorySkipsMissingOrPrivateAnswers(t *testing.T) {
	s, _ := sandbox(t)
	for _, events := range []string{
		stream("<think>secret"), stream("<analysis>hidden</analysis>"), stream("data:image/png;base64,AQID"), stream("![img](https://example.invalid/x)"), stream("secret</think>visible"),
		`data: {"type":"response.output_text.delta","delta":"partial"}`,
		`data: {"type":"response.incomplete"}` + "\n" + stream("no"),
		`data: {"type":"response.completed","response":{"status":"failed","output":[{"type":"message","role":"assistant","content":"failed"}]}}`,
		`data: {"type":"response.completed","response":{"output":[{"type":"message","phase":"commentary","role":"assistant","content":"checking"}]}}`,
		`data: {"type":"response.completed","response":{"output":[{"type":"message","phase":"final_answer","role":"assistant","content":[{"type":"output_image"}]}]}}`,
	} {
		tap := s.Begin(1, 11, "s", []byte(question), time.Now())
		require.NotNil(t, tap)
		tap.Observe([]byte(events))
		require.Nil(t, tap.Finish(), events)
		require.Empty(t, s.slots)
		require.Empty(t, s.queue)
	}
}

func toolResult(prev string) string {
	return fmt.Sprintf(`{"previous_response_id":%q,"input":[{"type":"function_call_output","output":"not stored"}]}`, prev)
}

func TestPostgresHistoryOneEncryptedPairForManyTools(t *testing.T) {
	s, b := isolated(t)
	ctx := t.Context()
	prev := ""
	for i := 0; i < 49; i++ {
		body := mixedQuestion
		if i > 0 {
			body = toolResult(prev)
		}
		prev = fmt.Sprintf("resp_%d", i)
		a := collect(t, s, 11, "serial", body, strings.Replace(tool, "resp_tool", prev, 1), fmt.Sprint(i))
		ledger(t, s, a)
		require.NoError(t, s.store(ctx, a))
	}
	require.Len(t, b.data, 1)
	for name, ciphertext := range b.data {
		require.NotContains(t, string(ciphertext), "订单")
		plain, e := s.fetch(ctx, name)
		require.NoError(t, e)
		require.JSONEq(t, `{"prompt":"看一下订单","answer":""}`, string(plain))
	}
	var persisted int
	require.NoError(t, s.db.QueryRow(`SELECT (SELECT count(*) FROM conversation_turns)+(SELECT count(*) FROM conversation_objects)+(SELECT count(*) FROM conversation_requests)`).Scan(&persisted))
	require.Equal(t, 51, persisted)
	pending, err := s.Search(ctx, 1, day(11))
	require.NoError(t, err)
	require.Len(t, pending.Items, 1)
	require.Equal(t, "running", pending.Items[0].Status)
	require.Equal(t, 49, pending.Requests)
	for _, key := range []int64{11, 12} {
		wrong := collect(t, s, key, "different", toolResult(prev), mixedFinal, "mix")
		require.ErrorIs(t, s.store(ctx, wrong), ErrDenied)
	}
	last := collect(t, s, 11, "serial", toolResult(prev), mixedFinal, "final")
	ledger(t, s, last)
	require.NoError(t, s.store(ctx, last))
	require.ErrorIs(t, s.store(ctx, last), ErrDenied)
	retireReplaced(t, s)
	require.Len(t, b.data, 1)
	for object := range b.data {
		require.True(t, strings.HasPrefix(object, "history/v1/7d/qa/"))
		body, e := s.fetch(ctx, object)
		require.NoError(t, e)
		require.JSONEq(t, `{"prompt":"看一下订单","answer":"处理完成。\n- 项目一\n- 项目二"}`, string(body))
	}
	f := day(11)
	f.Thread = last.thread
	page, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, 50, page.Requests)
	require.Equal(t, 1, page.Turns)
	require.InDelta(t, 0.625, page.Cost, 0.000001)
	require.Equal(t, "看一下订单", page.Items[0].Title)
	require.Equal(t, "处理完成。\n- 项目一\n- 项目二", page.Items[0].Answer)
	f.Keyword = "progress"
	hidden, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Empty(t, hidden.Items)
	require.NoError(t, s.db.QueryRow("SELECT count(*) FROM usage_logs").Scan(&persisted))
	require.Equal(t, 50, persisted)
}

func TestPostgresHistoryCannotResumeExpiredOrStoppedQuestion(t *testing.T) {
	s, b := isolated(t)
	ctx := t.Context()
	a := collect(t, s, 11, "session", question, tool, "a")
	require.NoError(t, s.store(ctx, a))
	_, err := s.db.Exec(`UPDATE conversation_turns SET expires_at=now()-interval '1 second'`)
	require.NoError(t, err)
	v := collect(t, s, 11, "session", toolResult("resp_tool"), stream("no"), "end")
	require.ErrorIs(t, s.store(ctx, v), ErrDenied)
	require.NoError(t, s.sweep(ctx))
	require.Empty(t, b.data)
	require.NoError(t, s.store(ctx, a))
	require.NoError(t, s.Recording(ctx, 1, 11, a.grant.generation, false, false))
	require.Len(t, b.data, 1)
	require.ErrorIs(t, s.store(ctx, v), ErrDenied)
	require.Len(t, b.data, 1)
}

func TestPostgresHistoryReplayAndParallelRequests(t *testing.T) {
	s, b := isolated(t)
	ctx := t.Context()
	first := collect(t, s, 11, "session", question, mixedFinal, "first")
	require.NoError(t, s.store(ctx, first))
	first.request = "retry"
	require.ErrorIs(t, s.store(ctx, first), ErrDenied)
	for i := range 2 {
		step := collect(t, s, 11, "session", question, strings.Replace(tool, "resp_tool", fmt.Sprintf("resp_%d", i), 1), fmt.Sprint(i))
		require.NoError(t, s.store(ctx, step))
	}
	fallback := strings.TrimSuffix(question, "]}") + `,{"type":"function_call_output","output":"none"}]}`
	require.ErrorIs(t, s.store(ctx, collect(t, s, 11, "session", fallback, stream("unknown"), "unmatched")), ErrDenied)
	for i := range 2 {
		require.NoError(t, s.store(ctx, collect(t, s, 11, "session", toolResult(fmt.Sprintf("resp_%d", i)), stream("reply"), fmt.Sprintf("end%d", i))))
	}
	retireReplaced(t, s)
	require.Len(t, b.data, 3)
}

func TestHistoryPhasesAndIndirectMedia(t *testing.T) {
	s, _ := sandbox(t)
	q := `{"input":"[Image #1] 怎么处理？"}`
	events := `data: {"type":"response.output_item.done","item":{"type":"message","role":"assistant","phase":"commentary","content":"hold"}}
data: {"type":"response.output_item.added","item":{"type":"message","role":"assistant","phase":"final_answer"}}
data: {"type":"response.output_text.delta","delta":"完成。"}
data: {"type":"response.completed","response":{}}
`
	a := collect(t, s, 11, "s", q, events, "a")
	require.Equal(t, "怎么处理？", a.prompt)
	require.Equal(t, "完成。", a.answer)
	a = collect(t, s, 11, "s", q, `data: {"type":"response.completed","response":{"output":[{"type":"image_generation_call","result":"never"},{"type":"message","role":"assistant","content":"图片已生成。 https://example.invalid/a.png"}]}}`, "b")
	require.Equal(t, "图片已生成。", a.answer)
	require.Equal(t, "complete", a.status)
	for _, output := range []string{`[{"type":"reasoning"}]`, `[{"type":"image_generation_call","result":"ignored"}]`, `[{"type":"message","role":"assistant","content":"maybe"},{"type":"message","role":"assistant","phase":"commentary","content":"only progress"}]`} {
		tap := s.Begin(1, 11, "s", []byte(q), time.Now())
		require.NotNil(t, tap)
		tap.Observe([]byte(`data: {"type":"response.output_text.delta","delta":"progress"}` + "\n" + `data: {"type":"response.completed","response":{"output":` + output + `}}`))
		require.Nil(t, tap.Finish())
	}
}

func TestLocalImageDiagnosticIsNotAQuestion(t *testing.T) {
	s, _ := sandbox(t)
	const problem = "Codex could not read the local image at `missing.png`: file not found (os error 2)"
	const second = "Codex could not read the local image at `-`: 系统找不到指定的文件。 (os error 2)"
	part := func(text string) map[string]string { return map[string]string{"type": "input_text", "text": text} }
	input := func(parts ...map[string]string) string {
		raw, err := json.Marshal(parts)
		require.NoError(t, err)
		return `{"input":[{"role":"user","content":` + string(raw) + `}]}`
	}
	body := input(part(`<image name=[Image #1] path="sample.png">`), map[string]string{"type": "input_image"}, part("</image>"), part(problem), part(second), part("图片是什么颜色？"))
	a := collect(t, s, 11, "session", body, stream("绿色"), "image-request")
	require.Equal(t, "图片是什么颜色？", a.prompt)
	require.Equal(t, "绿色", a.answer)
	require.Nil(t, s.Begin(1, 11, "session", []byte(input(part(problem))), time.Now()))
	for _, q := range []string{"怎么处理这个提示？" + problem, problem + "\n请解释", "Codex could not read the local image at which step?", "## My request:\n请解释 " + problem} {
		got := collect(t, s, 11, "session", input(part(q)), stream(problem), "request")
		require.Equal(t, strings.TrimPrefix(q, "## My request:\n"), got.prompt)
		require.Equal(t, problem, got.answer)
	}
}
