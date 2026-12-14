package buildstep

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Each site's fittcore has an AI of its own (Sarunporn, DV, 5 Dec 2026): an OpenAI-style
// ai-proxy at …/api/companies/<company>/ai-proxy/v1, model fittcore-chat at every site,
// a key per site. With FITT_FEEDBACK_AI_MODEL set, the app's route asks
// {FITT_FEEDBACK_AI_URL}/chat/completions itself, with {model, stream:false} and the key
// as Bearer: the instructions, the answer's shape, the page and the pins go in the system
// message, each message's text becomes its content, pictures go as image_url, and the
// answer is choices[0].message.content as JSON {reply, draft}. Without the model the
// route asks CRN's connector as before.

type fakeChat struct {
	*httptest.Server
	mu     sync.Mutex
	paths  []string
	auth   []string
	raw    []string
	got    []map[string]any
	answer func(w http.ResponseWriter, body string)
}

const chatMove = `{"reply":"อยากให้ไปอยู่ใต้ตารางรายการใช่ไหมครับ","draft":{"text":"ย้ายปุ่ม \"บันทึก\" ไปไว้ใต้ตารางรายการ","category":"feature","priority":"med"}}`

func newFakeChat(t *testing.T) *fakeChat {
	f := &fakeChat{}
	f.answer = func(w http.ResponseWriter, _ string) { chatReply(w, chatMove) }
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.paths = append(f.paths, r.Method+" "+r.URL.Path)
		f.auth = append(f.auth, r.Header.Get("authorization"))
		f.raw = append(f.raw, string(raw))
		f.got = append(f.got, body)
		f.mu.Unlock()
		f.answer(w, string(raw))
	}))
	t.Cleanup(f.Close)
	return f
}

// chatReply answers as an OpenAI-style /chat/completions does, with content as the
// model's text.
func chatReply(w http.ResponseWriter, content string) {
	w.Header().Set("content-type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"id": "chatcmpl-1", "object": "chat.completion", "model": "fittcore-chat",
		"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
			"message": map[string]any{"role": "assistant", "content": content}}},
	})
}

func chatEnv(f *fakeChat) map[string]string {
	return map[string]string{
		"FITT_FEEDBACK_AI_URL":   f.URL + "/api/companies/c1/ai-proxy/v1/",
		"FITT_FEEDBACK_AI_KEY":   "site-key-1",
		"FITT_FEEDBACK_AI_MODEL": "fittcore-chat",
	}
}

// messagesOf is the chat the proxy was sent in its i-th call.
func messagesOf(t *testing.T, f *fakeChat, i int) []map[string]any {
	t.Helper()
	list, _ := f.got[i]["messages"].([]any)
	var out []map[string]any
	for _, m := range list {
		mm, _ := m.(map[string]any)
		out = append(out, mm)
	}
	return out
}

func TestAssistAsksTheSitesAIProxyWhenAModelIsSet(t *testing.T) {
	eachLayout(t, func(t *testing.T, route string) {
		ai := newFakeChat(t)
		got := runStepsEnv(t, route, chatEnv(ai), assistStep(`{"messages":[]}`), assistStep(askMove))
		if got[0].Status != 200 || got[0].Body != `{"on":true}` {
			t.Fatalf("probe: %d %s", got[0].Status, got[0].Body)
		}
		if got[1].Status != 200 || got[1].Body != `{"reply":"อยากให้ไปอยู่ใต้ตารางรายการใช่ไหมครับ","draft":{"text":"ย้ายปุ่ม \"บันทึก\" ไปไว้ใต้ตารางรายการ","category":"feature","priority":"med"}}` {
			t.Fatalf("assist: %d %s", got[1].Status, got[1].Body)
		}
		if len(ai.got) != 1 || ai.paths[0] != "POST /api/companies/c1/ai-proxy/v1/chat/completions" {
			t.Fatalf("the proxy was asked %v", ai.paths)
		}
		if ai.auth[0] != "Bearer site-key-1" {
			t.Errorf("authorization = %q", ai.auth[0])
		}
		sent := ai.got[0]
		if sent["model"] != "fittcore-chat" || sent["stream"] != false || len(sent) != 3 {
			t.Errorf("want only model, stream:false and messages, sent %s", ai.raw[0])
		}
		msgs := messagesOf(t, ai, 0)
		if len(msgs) != 2 || msgs[0]["role"] != "system" || msgs[1]["role"] != "user" || msgs[1]["content"] != "ย้ายปุ่มบันทึกไปไว้ใต้ตารางได้ไหม" {
			t.Fatalf("messages: %s", ai.raw[0])
		}
		system, _ := msgs[0]["content"].(string)
		for _, want := range []string{"ได้ไหม", "never promise", "JSON", `"draft"`, `"category"`, "/deals", "ปุ่มบันทึก"} {
			if !strings.Contains(system, want) {
				t.Errorf("the system message lacks %q:\n%s", want, system)
			}
		}
	})
}

// The proxy gets turns as chat APIs take them: the customer speaks first and last, and
// two messages of one side in a row are one turn.
func TestAssistGivesTheProxyTheChatAsTurns(t *testing.T) {
	ai := newFakeChat(t)
	body := `{"messages":[{"role":"assistant","text":"a0"},{"role":"user","text":"u1"},{"role":"assistant","text":"a1"},` +
		`{"role":"user","text":"u2"},{"role":"user","text":"u3"}]}`
	got := runStepsEnv(t, ticketRoute(t), chatEnv(ai), assistStep(body))
	if got[0].Status != 200 {
		t.Fatalf("got %d %s", got[0].Status, got[0].Body)
	}
	msgs := messagesOf(t, ai, 0)
	var turns []string
	for _, m := range msgs[1:] {
		turns = append(turns, m["role"].(string)+":"+m["content"].(string))
	}
	if strings.Join(turns, "|") != "user:u1|assistant:a1|user:u2\nu3" {
		t.Errorf("turns: %q", turns)
	}
	ended := `{"messages":[{"role":"user","text":"u1"},{"role":"assistant","text":"a1"}]}`
	if got := runStepsEnv(t, ticketRoute(t), chatEnv(ai), assistStep(ended)); got[0].Status != 400 {
		t.Errorf("a chat that ends with the AI: got %d %s, want 400", got[0].Status, got[0].Body)
	}
	if len(ai.got) != 1 {
		t.Errorf("the proxy was asked %d times, want once", len(ai.got))
	}
}

const (
	pngData  = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAwS2OUAAAAABJRU5ErkJggg=="
	pdfData  = "JVBERi0xLjQKJcOkw7zDtsOfCg=="
	xlsxData = "UEsDBBQAAAAIAA=="
)

const askWithFiles = `{"messages":[{"role":"user","text":"อยากได้เมนูใหม่จากเอกสารไฟล์นี้"}],"files":[` +
	`{"name":"ตัวอย่าง.pdf","type":"application/pdf","data":"` + pdfData + `"},` +
	`{"name":"ฟิลด์.xlsx","type":"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet","data":"` + xlsxData + `"},` +
	`{"name":"จุดที่ 1.png","type":"image/png","data":"` + pngData + `"}]}`

// Pictures go to the proxy as image_url; any other file does not, and the customer is
// told which (DV, 5 Dec 2026).
func TestAssistSendsThePictureAndSaysWhichFilesTheAIDidNotGet(t *testing.T) {
	ai := newFakeChat(t)
	got := runStepsEnv(t, ticketRoute(t), chatEnv(ai), assistStep(askWithFiles))
	if got[0].Status != 200 {
		t.Fatalf("got %d %s", got[0].Status, got[0].Body)
	}
	if strings.Contains(ai.raw[0], pdfData) || strings.Contains(ai.raw[0], xlsxData) {
		t.Errorf("a document went to the proxy: %s", ai.raw[0])
	}
	msgs := messagesOf(t, ai, 0)
	parts, _ := msgs[len(msgs)-1]["content"].([]any)
	var images, texts []string
	for _, p := range parts {
		pp, _ := p.(map[string]any)
		switch pp["type"] {
		case "image_url":
			u, _ := pp["image_url"].(map[string]any)
			images = append(images, u["url"].(string))
		case "text":
			texts = append(texts, pp["text"].(string))
		}
	}
	if len(images) != 1 || images[0] != "data:image/png;base64,"+pngData {
		t.Errorf("pictures sent: %v", images)
	}
	if len(texts) == 0 || texts[0] != "อยากได้เมนูใหม่จากเอกสารไฟล์นี้" || !strings.Contains(strings.Join(texts, "\n"), "จุดที่ 1.png") {
		t.Errorf("texts sent: %q", texts)
	}
	var back map[string]any
	json.Unmarshal([]byte(got[0].Body), &back)
	notice, _ := back["notice"].(string)
	for _, want := range []string{"ตัวอย่าง.pdf", "ฟิลด์.xlsx", "ไม่ได้"} {
		if !strings.Contains(notice, want) {
			t.Errorf("the notice lacks %q: %s", want, got[0].Body)
		}
	}
	if strings.Contains(notice, "จุดที่ 1.png") {
		t.Errorf("the notice names a picture the AI got: %s", notice)
	}
}

// When the proxy refuses the pictures, the route asks again without them and tells the
// customer that the AI answered from the text alone.
func TestAssistAsksAgainWithoutPicturesTheProxyRefuses(t *testing.T) {
	ai := newFakeChat(t)
	ai.answer = func(w http.ResponseWriter, body string) {
		if strings.Contains(body, "image_url") {
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"image input is not supported"}}`)
			return
		}
		chatReply(w, chatMove)
	}
	body := `{"messages":[{"role":"user","text":"ปุ่มนี้"}],"files":[{"name":"จุดที่ 1.png","type":"image/png","data":"` + pngData + `"}]}`
	got := runStepsEnv(t, ticketRoute(t), chatEnv(ai), assistStep(body))
	if got[0].Status != 200 || len(ai.got) != 2 {
		t.Fatalf("got %d %s after %d calls", got[0].Status, got[0].Body, len(ai.got))
	}
	if strings.Contains(ai.raw[1], "image_url") || strings.Contains(ai.raw[1], pngData) || !strings.Contains(ai.raw[1], "ปุ่มนี้") {
		t.Errorf("the second call: %s", ai.raw[1])
	}
	var back map[string]any
	json.Unmarshal([]byte(got[0].Body), &back)
	if back["reply"] != "อยากให้ไปอยู่ใต้ตารางรายการใช่ไหมครับ" || !strings.Contains(back["notice"].(string), "รูป") {
		t.Errorf("answer: %s", got[0].Body)
	}
}

// The model's text is shown as the reply when it is not the JSON asked for, with no draft
// (DV, 5 Dec 2026). JSON in a code fence or after a line of text still counts, and a
// draft of a kind or priority the form does not have keeps its text.
func TestAssistReadsWhatTheModelWrote(t *testing.T) {
	route := ticketRoute(t)
	for name, tc := range map[string]struct{ content, want string }{
		"plain text":        {"สวัสดีครับ อยากแก้ตรงไหนครับ", `{"reply":"สวัสดีครับ อยากแก้ตรงไหนครับ","draft":null}`},
		"fenced json":       {"```json\n" + chatMove + "\n```", `{"reply":"อยากให้ไปอยู่ใต้ตารางรายการใช่ไหมครับ","draft":{"text":"ย้ายปุ่ม \"บันทึก\" ไปไว้ใต้ตารางรายการ","category":"feature","priority":"med"}}`},
		"json after a line": {"ได้ครับ\n{\"reply\":\"บอกเพิ่มได้ไหมครับว่าอยู่หน้าไหน\",\"draft\":null}", `{"reply":"บอกเพิ่มได้ไหมครับว่าอยู่หน้าไหน","draft":null}`},
		"a stranger's kind": {`{"reply":"ร่างให้แล้วครับ","draft":{"text":"เพิ่มปุ่มพิมพ์","category":"enhancement","priority":"urgent"}}`,
			`{"reply":"ร่างให้แล้วครับ","draft":{"text":"เพิ่มปุ่มพิมพ์","category":"feature","priority":"med"}}`},
	} {
		ai := newFakeChat(t)
		ai.answer = func(w http.ResponseWriter, _ string) { chatReply(w, tc.content) }
		got := runStepsEnv(t, route, chatEnv(ai), assistStep(askMove))
		if got[0].Status != 200 || got[0].Body != tc.want {
			t.Errorf("%s: got %d %s", name, got[0].Status, got[0].Body)
		}
	}
	for name, answer := range map[string]string{
		"empty text": `{"choices":[{"message":{"role":"assistant","content":"  "}}]}`,
		"no choices": `{"choices":[]}`,
		"not json":   `oops`,
	} {
		ai := newFakeChat(t)
		ai.answer = func(w http.ResponseWriter, _ string) { io.WriteString(w, answer) }
		got := runStepsEnv(t, route, chatEnv(ai), assistStep(askMove))
		if got[0].Status != 502 || !strings.Contains(got[0].Body, `"bad_answer"`) {
			t.Errorf("%s: got %d %s", name, got[0].Status, got[0].Body)
		}
	}
}

// 401, 429 and 5xx each have their own words in the widget (DV, 5 Dec 2026). What the
// AI said is never passed on: it can quote the key.
func TestAssistSaysWhyTheAIDidNotAnswer(t *testing.T) {
	route := ticketRoute(t)
	for status, want := range map[int]string{401: "ai_key_refused", 403: "ai_key_refused", 429: "ai_busy", 500: "ai_unreachable", 503: "ai_unreachable"} {
		ai := newFakeChat(t)
		ai.answer = func(w http.ResponseWriter, _ string) {
			w.WriteHeader(status)
			io.WriteString(w, `{"error":{"message":"bad key site-key-1"}}`)
		}
		got := runStepsEnv(t, route, chatEnv(ai), assistStep(askWithFiles))
		if !strings.Contains(got[0].Body, `"`+want+`"`) || got[0].Status == 200 {
			t.Errorf("%d: got %d %s, want %s", status, got[0].Status, got[0].Body, want)
		}
		if strings.Contains(got[0].Body, "site-key-1") {
			t.Errorf("%d: the AI's words were passed on: %s", status, got[0].Body)
		}
		if len(ai.got) != 1 {
			t.Errorf("%d: the proxy was asked %d times, want once", status, len(ai.got))
		}
	}
	// CRN's connector answers 401 to a wrong app key: the same words.
	old := newFakeAI(t)
	old.answer = func(w http.ResponseWriter) { w.WriteHeader(401) }
	got := runStepsEnv(t, route, map[string]string{"FITT_FEEDBACK_AI_URL": old.URL}, assistStep(askMove))
	if !strings.Contains(got[0].Body, `"ai_key_refused"`) {
		t.Errorf("CRN's connector refusing the key: got %d %s", got[0].Status, got[0].Body)
	}
}

// The widget shows the route's notice apart from the AI's reply, and a refused key, a busy
// AI and a down AI each in Thai.
func TestTheWidgetSaysWhyTheAssistantDidNotAnswer(t *testing.T) {
	for _, want := range []string{`typeof r.data.notice === "string"`, `say("note", r.data.notice)`,
		`ai_key_refused:`, `ai_busy:`, `ai_unreachable:`} {
		if !strings.Contains(feedbackWidgetJS, want) {
			t.Errorf("the widget lacks %s", want)
		}
	}
}
