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
	csvData  = "YSxiCjEsMgo="
	xlsxType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

const askWithFiles = `{"messages":[{"role":"user","text":"อยากได้เมนูใหม่จากเอกสารไฟล์นี้"}],"files":[` +
	`{"name":"ตัวอย่าง.pdf","type":"application/pdf","data":"` + pdfData + `"},` +
	`{"name":"ฟิลด์.xlsx","type":"` + xlsxType + `","data":"` + xlsxData + `"},` +
	`{"name":"รายการ.csv","type":"text/csv","data":"` + csvData + `"},` +
	`{"name":"จุดที่ 1.png","type":"image/png","data":"` + pngData + `"}]}`

// sentParts is what the last user message of the proxy's i-th call holds: its texts, its
// pictures' URLs, and its documents as filename=file_data.
func sentParts(t *testing.T, f *fakeChat, i int) (texts, images, docs []string) {
	t.Helper()
	msgs := messagesOf(t, f, i)
	parts, _ := msgs[len(msgs)-1]["content"].([]any)
	for _, p := range parts {
		pp, _ := p.(map[string]any)
		switch pp["type"] {
		case "image_url":
			u, _ := pp["image_url"].(map[string]any)
			images = append(images, u["url"].(string))
		case "file":
			d, _ := pp["file"].(map[string]any)
			docs = append(docs, d["filename"].(string)+"="+d["file_data"].(string))
		case "text":
			texts = append(texts, pp["text"].(string))
		}
	}
	return texts, images, docs
}

func noticeOf(t *testing.T, body string) string {
	t.Helper()
	var back map[string]any
	json.Unmarshal([]byte(body), &back)
	notice, _ := back["notice"].(string)
	return notice
}

// Pictures go to the proxy as image_url, PDF, Word and Excel as file (Sarunporn, 14 Dec
// 2026); a text file does not, and the customer is told which the AI did not get.
func TestAssistSendsPicturesAndDocumentsToTheProxy(t *testing.T) {
	ai := newFakeChat(t)
	got := runStepsEnv(t, ticketRoute(t), chatEnv(ai), assistStep(askWithFiles))
	if got[0].Status != 200 {
		t.Fatalf("got %d %s", got[0].Status, got[0].Body)
	}
	texts, images, docs := sentParts(t, ai, 0)
	if len(images) != 1 || images[0] != "data:image/png;base64,"+pngData {
		t.Errorf("pictures sent: %v", images)
	}
	want := []string{"ตัวอย่าง.pdf=data:application/pdf;base64," + pdfData, "ฟิลด์.xlsx=data:" + xlsxType + ";base64," + xlsxData}
	if strings.Join(docs, "|") != strings.Join(want, "|") {
		t.Errorf("documents sent: %v", docs)
	}
	if strings.Contains(ai.raw[0], csvData) {
		t.Errorf("the text file went to the proxy: %s", ai.raw[0])
	}
	all := strings.Join(texts, "\n")
	if len(texts) == 0 || texts[0] != "อยากได้เมนูใหม่จากเอกสารไฟล์นี้" || !strings.Contains(all, "จุดที่ 1.png") || !strings.Contains(all, "ตัวอย่าง.pdf") {
		t.Errorf("texts sent: %q", texts)
	}
	notice := noticeOf(t, got[0].Body)
	if !strings.Contains(notice, "รายการ.csv") || !strings.Contains(notice, "ไม่ได้อ่าน") {
		t.Errorf("the notice does not name the text file: %s", got[0].Body)
	}
	for _, sent := range []string{"ตัวอย่าง.pdf", "ฟิลด์.xlsx", "จุดที่ 1.png"} {
		if strings.Contains(notice, sent) {
			t.Errorf("the notice names %s, which the AI got: %s", sent, notice)
		}
	}
}

// A file over 10 MiB does not go (Sarunporn, 14 Dec 2026): the customer is told.
func TestAssistKeepsAFileOverTenMiBFromTheProxy(t *testing.T) {
	ai := newFakeChat(t)
	s := assistStep(`{"messages":[{"role":"user","text":"ตามไฟล์นี้"}],"files":[{"name":"ใหญ่.pdf","type":"application/pdf","data":"@@PAD@@"}]}`)
	s.Pad = 13985000 // base64 of 10,488,750 bytes, over 10 MiB, and the body under the route's 14 MiB
	got := runStepsEnv(t, ticketRoute(t), chatEnv(ai), s)
	if got[0].Status != 200 || len(ai.got) != 1 {
		t.Fatalf("got %d %.300s after %d calls", got[0].Status, got[0].Body, len(ai.got))
	}
	if strings.Contains(ai.raw[0], "AAAAAAAA") {
		t.Error("the file over 10 MiB went to the proxy")
	}
	if notice := noticeOf(t, got[0].Body); !strings.Contains(notice, "ใหญ่.pdf") || !strings.Contains(notice, "10 MB") {
		t.Errorf("notice: %s", got[0].Body)
	}
}

// When the proxy refuses what was attached, the route asks again without the documents,
// then without the pictures, and tells the customer which files the AI did not read.
func TestAssistAsksAgainWithoutTheFilesTheProxyRefuses(t *testing.T) {
	refusing := func(marks ...string) func(w http.ResponseWriter, body string) {
		return func(w http.ResponseWriter, body string) {
			for _, m := range marks {
				if strings.Contains(body, m) {
					w.Header().Set("content-type", "application/json")
					w.WriteHeader(400)
					io.WriteString(w, `{"error":{"message":"input not supported"}}`)
					return
				}
			}
			chatReply(w, chatMove)
		}
	}
	for name, tc := range map[string]struct {
		marks        []string
		calls        int
		unread, read []string
	}{
		"documents": {[]string{`"type":"file"`}, 2, []string{"ตัวอย่าง.pdf", "ฟิลด์.xlsx"}, []string{"จุดที่ 1.png"}},
		"all files": {[]string{`"type":"file"`, `"image_url"`}, 3, []string{"ตัวอย่าง.pdf", "ฟิลด์.xlsx", "จุดที่ 1.png"}, nil},
	} {
		ai := newFakeChat(t)
		ai.answer = refusing(tc.marks...)
		got := runStepsEnv(t, ticketRoute(t), chatEnv(ai), assistStep(askWithFiles))
		if got[0].Status != 200 || len(ai.got) != tc.calls {
			t.Fatalf("%s: got %d %s after %d calls", name, got[0].Status, got[0].Body, len(ai.got))
		}
		last := ai.raw[len(ai.raw)-1]
		if strings.Contains(last, pdfData) || !strings.Contains(last, "อยากได้เมนูใหม่") || strings.Contains(last, pngData) == (tc.read == nil) {
			t.Errorf("%s: the last call: %.400s", name, last)
		}
		notice := noticeOf(t, got[0].Body)
		for _, n := range tc.unread {
			if !strings.Contains(notice, n) {
				t.Errorf("%s: the notice does not name %s: %s", name, n, notice)
			}
		}
		for _, n := range tc.read {
			if strings.Contains(notice, n) {
				t.Errorf("%s: the notice names %s, which the AI read: %s", name, n, notice)
			}
		}
		if back := got[0].Body; !strings.Contains(back, "อยากให้ไปอยู่ใต้ตารางรายการใช่ไหมครับ") {
			t.Errorf("%s: answer %s", name, back)
		}
	}
	ai := newFakeChat(t)
	ai.answer = refusing(`"image_url"`)
	body := `{"messages":[{"role":"user","text":"ปุ่มนี้"}],"files":[{"name":"จุดที่ 1.png","type":"image/png","data":"` + pngData + `"}]}`
	got := runStepsEnv(t, ticketRoute(t), chatEnv(ai), assistStep(body))
	if got[0].Status != 200 || len(ai.got) != 2 || strings.Contains(ai.raw[1], "image_url") || !strings.Contains(noticeOf(t, got[0].Body), "จุดที่ 1.png") {
		t.Errorf("pictures alone: got %d %s after %d calls", got[0].Status, got[0].Body, len(ai.got))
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

// A document attached in the chat goes to the AI, and what it hides (a hidden sheet, a
// comment) may go too: the customer is told once a chat, at the first one (Sarunporn, 14
// Dec 2026). Nothing a browser can read names the AI's maker (the user, 14 Dec 2026).
func TestTheChatSaysWhatADocumentSendsAndNeverWhoseAIItIs(t *testing.T) {
	for _, want := range []string{"ai.warned", "HIDDEN_NOTE", "ซ่อน"} {
		if !strings.Contains(feedbackWidgetJS, want) {
			t.Errorf("the widget lacks %q", want)
		}
	}
	_, route := feedbackRoute("app", ".tsx", "http://x.test/feedback")
	for name, src := range map[string]string{"widget": feedbackWidgetJS, "route": route} {
		for _, maker := range []string{"gemini", "google", "openai", "anthropic"} {
			if strings.Contains(strings.ToLower(src), maker) {
				t.Errorf("the %s names %q", name, maker)
			}
		}
	}
}

// A document's filename for the proxy is a plain file name with the extension of its
// type: whatever the browser sent as its name, the proxy never gets a path, a control
// character or a hidden name. The name as sent stays in the text beside it.
func TestAssistGivesTheProxyPlainFileNames(t *testing.T) {
	ai := newFakeChat(t)
	file := func(name, typ, data string) string {
		return `{"name":"` + name + `","type":"` + typ + `","data":"` + data + `"}`
	}
	body := `{"messages":[{"role":"user","text":"ตามไฟล์"}],"files":[` +
		file(`../../ลับ/สเปก`, "application/pdf", pdfData) + `,` +
		file(`a\u0007b\\c.DOCX`, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", xlsxData) + `,` +
		file(`.ซ่อน.xlsx`, xlsxType, xlsxData) + `,` +
		file(`..`, "application/pdf", pdfData) + `,` +
		file(` .ซ่อน.pdf`, "application/pdf", pdfData) + `,` +
		file(`abc\u202efdp.pdf`, "application/pdf", pdfData) + `,` +
		file(`x／y∕ฟิลด์.pdf`, "application/pdf", pdfData) + `]}`
	got := runStepsEnv(t, ticketRoute(t), chatEnv(ai), assistStep(body))
	if got[0].Status != 200 {
		t.Fatalf("got %d %s", got[0].Status, got[0].Body)
	}
	texts, _, docs := sentParts(t, ai, 0)
	var names []string
	for _, d := range docs {
		names = append(names, d[:strings.Index(d, "=")])
	}
	if strings.Join(names, "|") != "สเปก.pdf|c.DOCX|ซ่อน.xlsx|file.pdf|ซ่อน.pdf|abcfdp.pdf|ฟิลด์.pdf" {
		t.Errorf("filenames: %q", names)
	}
	if !strings.Contains(strings.Join(texts, "\n"), "file: ../../ลับ/สเปก") {
		t.Errorf("the name as sent is not in the text: %q", texts)
	}
}
