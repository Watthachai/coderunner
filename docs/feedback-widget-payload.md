# Feedback Widget — Payload Spec (สำหรับ receiver ฝั่ง FTC DV)

> ปุ่ม 💬 feedback ที่ CRN ฝังในทุก demo (`fitt-feedback.js`) ส่งอะไร ไปไหน — เอาไปทำ endpoint รับได้เลย
> ทุกค่ายืนยันจาก source จริง `internal/buildstep/fitt-feedback.js`

---

## 1. Endpoint

```
POST  {FITT_FEEDBACK_URL}
Content-Type: application/json
```

- **endpoint อ่านจาก RUNTIME env `FITT_FEEDBACK_URL`** — widget POST เข้า route ของแอปเอง (`/api/fitt-feedback`) แล้ว server ของแอปส่ง body เดิมต่อไป `FITT_FEEDBACK_URL` ที่อ่านตอนมี feedback เข้ามาแต่ละครั้ง → operator ตั้งค่าเองต่อ deployment **ไม่ต้อง rebuild** (ตั้งใน Run demo Environment เหมือน `DATABASE_URL`). เบราว์เซอร์คุยกับแอปเท่านั้น; เครื่องที่รันแอปต้องต่อถึง receiver ได้ · route รับ body ได้ไม่เกิน **25 MB** (เกิน = `413` ไม่ส่งต่อ) และ **ไม่ตาม redirect** (receiver ตอบ 3xx = `502`)
  ```
  FITT_FEEDBACK_URL=http://172.168.1.247:3101/api/ingest/feedback
  ```
  ใส่ **full URL รวม path เอง** → ไม่ต้องมี alias route
- **ไม่มี auth header** (widget ยิงตรง unauthenticated). ถ้า receiver ต้องการ auth ต้องแจ้ง CRN เพิ่ม
- **cookie (ตั้งแต่ 25 พ.ย. 2026):** แอปที่เปิดหน้าต่าง 📋 (`FITT_TICKET_WINDOW=1` และ origin ของ `FITT_FEEDBACK_URL` ตรงกับ `PLATFORM_FITTCORE_ORIGIN`) และ fittcore ตอบ `/api/auth/get-session` ว่ารู้จักผู้ส่ง: server ของแอปส่ง header `Cookie` ไปกับรายงานด้วย มีเฉพาะ cookie ของ fittcore ของคนนั้น คือชื่อที่ตรงกับ `^(__Secure-|__Host-)?paperclip-[A-Za-z0-9_-]+\.(session_token|session_data|dont_remember)$` (fittcore ทุกเครื่องตั้ง prefix เป็น `paperclip-<instance id>` เช่น .222 = `paperclip-default.session_token`, DV 25 พ.ย. 2026) ไม่มี cookie อื่นของแอปเลย รวมถึง `better-auth.*` ที่อาจเป็น login ของแอปเอง fittcore ใช้ถามเองว่าใครส่ง (DV ขอ, OKR ส่งตรงเข้า fittcore ของ DV) · ไม่มีใครล็อกอิน ถาม fittcore ไม่ได้ หรือไม่ได้เปิด 📋: ส่งไม่มี cookie · ไม่ตาม redirect
- **ถาม fittcore ว่าใคร (ตั้งแต่ 26 พ.ย. 2026):** route ถาม `/api/auth/get-session` ด้วย cookie ของ fittcore ตามรูปแบบเดียวกันเท่านั้น ไม่ส่ง cookie อื่นของแอป (เช่น `ntc_session` ของ Film Job) และใส่ `Origin` เป็น origin ของ fittcore เอง (`PLATFORM_FITTCORE_ORIGIN`) เพราะ better-auth ไม่รับคำขอจาก server ที่ไม่มี Origin (DV 26 พ.ย. 2026) ถ้าไม่มี cookie ของ fittcore ก็ไม่ถาม · widget API (`/api/site/widget/v1/*`) ไม่มี `Origin` เลย และไม่มี cookie ยกเว้น `POST /auth/challenges` ที่ส่ง cookie ของ fittcore ไปด้วย ให้ fittcore อนุมัติจาก session ได้เอง
- **รับ POST จากหน้าของแอปเองเท่านั้น (ตั้งแต่ 26 พ.ย. 2026):** route ตอบ 403 กับ POST (รายงาน, แชต AI, การทำงานของ 📋) ที่ browser บอกว่ามาจากหน้าอื่น (`Sec-Fetch-Site` ไม่ใช่ `same-origin` หรือ browser รุ่นเก่าที่ `Origin` ไม่ตรงกับ host ของแอป) รวมถึงแอปอื่นบนเครื่องเดียวกันคนละ port เพราะ cookie นับเป็นไซต์เดียวกัน หน้าพวกนั้นจะได้ส่งเรื่องหรือผูก 📋 ในชื่อผู้ใช้ที่ล็อกอินอยู่ไม่ได้ (fittcore อนุมัติ challenge จาก session ได้เองแล้ว) GET ของ 📋 ก็เช็กแบบเดียวกัน และ POST ต้องมี header `X-Fitt-Feedback: 1` ที่ widget ใส่ให้ทุกครั้งที่เรียก route ของแอปเอง (หน้าอื่นใส่ header นี้เองไม่ได้ เพราะ browser จะถาม route ก่อนแบบ CORS preflight ซึ่ง route ไม่ตอบรับ) POST ที่ไม่มี header นี้ได้ 403 · ส่วนรายงานที่ส่งตรงไปที่ ingest ภายนอก (แอปที่ไม่ใช่ Next) widget ไม่ใส่ header นี้
- **ผู้ส่งของแต่ละ ticket ใน 📋 (ตั้งแต่ 27 พ.ย. 2026):** fittcore ของ DV ส่ง ticket ของทุกคนในบริษัทของแอป ใน `tickets[]` ของ op=list มี `sender_name` (ชื่อบัญชี fittcore หรืออีเมลถ้าไม่มีชื่อ, `null` ถ้าบัญชีถูกลบ) และ `sender_is_me` (boolean) · widget แสดง " · โดย <ชื่อ>" ใต้หัวข้อในแท็บ "ส่งแล้ว", "ส่งโดย <ชื่อ>" ในรายละเอียด และ " — <ชื่อ>" ในแท็บ "ประวัติการแก้ไข" · `sender_is_me` true = "คุณ" · ชื่อเป็น null แต่มี `sender_is_me` = "ผู้ส่งที่ไม่มีบัญชีแล้ว" · มี ticket ที่ `sender_is_me` false = หัวหน้าต่างเป็น "📋 ticket ของแอปนี้" และแท็บ "ส่งแล้ว" มีช่อง "เฉพาะของฉัน" กรองในเบราว์เซอร์ · ชื่อผ่าน esc() ทุกครั้ง · fittcore ที่ไม่ส่งสองช่องนี้ (ไซต์ลูกค้า เช่น NTC) หน้าต่างเหมือนเดิมทุกอย่าง · route ไม่เปลี่ยน ส่ง JSON ของ fittcore ต่อตามเดิม
- **จำนวนเรื่องต่อ build (ตั้งแต่ 30 พ.ย. 2026 ตอนนี้อยู่ในแท็บ "แก้ไขแล้ว"):** หัวของแต่ละ build ต่อท้ายจำนวน ticket แยกตาม `category` ของ ticket ใน build นั้น เช่น "build #24 (bug 2 · feature 5 · style 1)" · ลำดับ bug, feature, style แล้วตามด้วยประเภทอื่น (เช่น error ของ 🐞) ด้วยชื่อของมันเอง ผ่าน esc() · ประเภทที่เป็น 0 ไม่แสดง · build ที่ไม่มี ticket ไม่มีวงเล็บ · ticket ที่ไม่มี category ไม่นับ · นับในเบราว์เซอร์จากรายการที่ fittcore ส่งมา route ไม่เปลี่ยน
- **📋 ขอสิทธิ์เอง (ตั้งแต่ 30 พ.ย. 2026, DV):** เปิด 📋 แล้วยังไม่มี token widget ขอเองโดยไม่ต้องกด (POST `?op=login` พร้อม `quiet: true`) · fittcore ตอบ `auto_approved: true` = route poll ทันทีแล้วเข้ารายการเลย ระหว่างรอแสดงแค่ "กำลังเชื่อมต่อ fittcore…" ไม่มีรหัสและลิงก์ (route ไม่ส่ง code/url ของ challenge แบบนี้ให้เบราว์เซอร์เลย) · ไม่มีช่องนี้ (ไซต์ลูกค้า) = route ปล่อย challenge นั้นทิ้ง ตอบ `{ready:false, manual:true}` widget แสดงหน้า "ขอสิทธิ์จาก fittcore ก่อน" กับปุ่มเหมือนเดิม และ route จำไว้ ครั้งต่อไปไม่ถาม fittcore อีก (หลัง restart แอปจะมี challenge ที่ไม่มีใครเห็นหนึ่งอันต่อไซต์ หมดอายุเองใน 10 นาที) · token หาย (แอป restart, ครบ 8 ชั่วโมง, ได้ 401/403) widget ขอใหม่เองหนึ่งครั้ง ถ้ายังไม่ได้จึงแสดงหน้าขอสิทธิ์พร้อมเหตุผล · 403 `access_denied` ตอนสร้าง challenge = "ล็อกอิน fittcore ด้วยบัญชีของบริษัทก่อน" · challenge ที่อนุมัติเองแต่ไม่ได้ token ใน 30 วินาที = หน้าขอสิทธิ์พร้อมเหตุผล · token ยังอยู่บน server เท่านั้น ด่าน X-Fitt-Feedback / same-origin ไม่เปลี่ยน
- **แท็บ ค้นหา และคำอธิบายสถานะ (ตั้งแต่ 30 พ.ย. 2026, จาก feedback ผู้ใช้ OKR ใน build 25):** แท็บเป็น รอส่ง · ส่งแล้ว (ทุกเรื่องที่ส่งแล้ว) · อยู่ระหว่างดำเนินการ (`received`, `in_progress`, `in_review`) · แก้ไขแล้ว (`fixed`, `on_uat` แยกตาม build ล่าสุดก่อน หัว build มีจำนวนตามประเภท) แทนแท็บ "ประวัติการแก้ไข" · ใต้ป้ายสถานะ (`status_label` ตามที่ fittcore ส่ง ไม่แก้) มีบรรทัดอธิบายจาก CRN ตามรหัสสถานะ (THINT) รหัสที่ไม่รู้จักไม่มีบรรทัด · มีเส้นแบ่งระหว่างเรื่องและระหว่าง build · ช่องค้นหาใต้แท็บ ค้นข้อความ หน้า ประเภท สถานะ ผู้ส่ง คำตอบของ DV และเลข build ("#24", "build 24") ทุกคำต้องเจอ ค้นเฉพาะรายการที่โหลดแล้ว · ในแท็บรอส่ง "เลือกทั้งหมด" เลือกเฉพาะที่ค้นเจอ · Escape ในช่องค้นหาล้างคำก่อน กดอีกครั้งจึงปิดหน้าต่าง
- receiver ตอบ **2xx** → route ตอบ widget 204 → โชว์ "ส่งแล้ว ขอบคุณ ✓". receiver ตอบ non-2xx → route ส่ง status + body นั้นกลับ → โชว์ error. ต่อ receiver ไม่ได้ / เกิน 15 วินาที → 502
- **เปิด widget ต่อ build:** `"feedback_widget": true` ใน body ของ build หรือของ change request (`POST /internal/projects/{id}/edit`). change request ที่ไม่ใส่ field นี้คงสถานะเดิม; `false` = เอาออก

> ⚠️ แอปที่ build ก่อน CRN เวอร์ชันนี้ยัง POST ตรงไป URL ที่ฝังไว้ และส่งภาพเป็น SVG — ต้อง build ใหม่

---

## 2. Body (payload เต็ม)

```jsonc
{
  "project_id": "6cb637df-e8ed-4d78-aa4a-f4962a47b01c", // uuid (data-project) = demo ไหน
  "category":   "feature",           // enum: "bug" | "feature" | "style" | "error"  (default "feature")
  "priority":   "med",               // enum: "low" | "med" | "high"       (default "med")
  "note":       "ปุ่มบันทึกควรเป็นสีเขียว", // ข้อความหลักที่ user พิมพ์ (textarea)
  "page_url":   "http://localhost:4432/dashboard", // location.href หน้าที่กดส่ง
  "reporter":   "",                  // widget ส่ง "" เสมอ · แอปที่เปิด 📋: route ใส่อีเมลผู้ส่ง (ดูตาราง)
  "payload": {                       // object ซ้อน — context การ pin
    "pins": [                        // จุดที่ user ปักบน UI (0..N)
      {
        "selector":    "div.card > button.save",       // CSS path (หรือ "region" ถ้าปักพื้นที่)
        "label":       "ปุ่ม \"บันทึก\" ใน \"ขนาดกระจก\" · หน้าจอ \"รุ่นรถ\"", // สิ่งที่ปัก บอกด้วยคำบนหน้าจอ (ครอป: "พื้นที่ 200×48 · หน้าจอ … · ข้อความในกรอบ …")
        "note":        "เปลี่ยนเป็นสีเขียว",            // โน้ตต่อจุด (user พิมพ์แก้ได้)
        "box":         { "x": 120, "y": 340, "w": 200, "h": 48 }, // page coords (รวม scroll แล้ว) px
        "region_shot": "data:image/png;base64,iVBORw0K…"           // ภาพจุดนั้นเป็น PNG (ด้านยาวสุด ≤ 1600px); "" ถ้าเบราว์เซอร์วาดภาพไม่ได้
      }
    ],
    "full_shot":  "",                // ตอนนี้ "" เสมอ
    "viewport":   { "w": 1280, "h": 800 },  // ขนาด viewport ตอนส่ง
    "user_agent": "Mozilla/5.0 …"           // navigator.userAgent
  }
}
```

### field reference

| field | type | หมายเหตุ |
|---|---|---|
| `project_id` | uuid string | demo ไหน — map กับ CRN project |
| `category` | enum | `bug` \| `feature` \| `style` \| **`error`** (auto-detected system error) |
| `priority` | enum | `low` \| `med` \| `high` |
| `note` | string | ข้อความที่ลูกค้าพิมพ์ (หรือร่างจากผู้ช่วย 💬) อย่างเดียว ไม่เกิน 4,000 ตัวอักษร · โน้ตของแต่ละจุดไม่รวมมาที่นี่ · ถ้าไม่ได้ปักจุดบนหน้า widget ต่อท้ายด้วย `(หน้าจอ: <ชื่อหน้าจอ>)` เมื่อโน้ตยังไม่ได้บอกชื่อหน้าจอและยังมีที่ (ตั้งแต่ 25 พ.ย. 2026) |
| `page_url` | string (URL) | หน้าที่ user อยู่ตอนส่ง |
| `reporter` | string | widget ส่ง "" เสมอ · ตั้งแต่ 25 พ.ย. 2026 แอปที่เปิดหน้าต่าง 📋 (เงื่อนไขเดียวกับ `app_user_ref`) route ใส่อีเมลที่ fittcore ของบริษัทตอบมาจาก `/api/auth/get-session` ของคนที่ล็อกอินอยู่ ถ้าไม่มีใครล็อกอิน ถาม fittcore ไม่ได้ ไม่มีอีเมล หรืออีเมลยาวเกิน 400 ตัวอักษร ใส่ "" · ค่าที่ browser ใส่มาเอง route ทับเสมอ · อีเมลไปที่ fittcore ตัวเดียวกับที่ตอบมาเท่านั้น fittcore เก็บไว้ที่ไซต์ ไม่ส่งต่อให้ DV หน้า team-activity ของแอปนับรายงานของแต่ละคนด้วยค่านี้ (Jidapa, 25 พ.ย. 2026) · แอปที่ไม่ได้เปิด 📋 ส่งตามที่ widget ส่ง |
| `app_user_ref` | string | ใส่โดย route ของแอป (ไม่ใช่ widget) ตั้งแต่ 25 พ.ย. 2026 เฉพาะแอปที่เปิดหน้าต่าง 📋 (`FITT_TICKET_WINDOW=1` และ origin ของ `FITT_FEEDBACK_URL` ตรงกับ `PLATFORM_FITTCORE_ORIGIN`) และผู้ส่งล็อกอินผ่าน fittcore ของบริษัทอยู่: เป็น user id ของ fittcore ที่ route ถามจาก `/api/auth/get-session` แบบเดียวกับ 📋 ถ้ามี `payload.app_user` route ใส่ `ref` เป็นค่าเดียวกัน ไม่ใส่ชื่อหรืออีเมลในช่องนี้ (อีเมลไปที่ `reporter`) `app_user_ref` และ `payload.app_user.ref` ที่ browser ใส่มาเอง route เอาออกเสมอ ถ้าไม่มีใครล็อกอิน หรือถาม fittcore ไม่ได้ รายงานจะไปโดยไม่มีผู้ส่ง ส่วนรายงานที่ไม่ใช่ JSON object ได้ 400 (DV ใช้ค่านี้แยกว่ารายการไหนเป็นของใครใน 📋) |
| `payload.pins[]` | array | จุดปัก — ว่างได้ถ้ามีแค่ `note` · ไม่เกิน 20 จุด (นับรวมรูปที่แนบในแชต) |
| `payload.pins[].selector` | string | CSS path หรือ `"region"` |
| `payload.pins[].label` | string | ไม่เกิน 200 ตัวอักษร (นับแบบ JavaScript `length` ซึ่งไม่น้อยกว่าจำนวนตัวอักษรที่เห็น และไม่ตัดกลาง emoji) เพราะ relay และ Gateway ของ DV ที่ไซต์ลูกค้ารับ label ได้ไม่เกิน 200 ถ้าเกินจะปฏิเสธทั้งรายการ (DV, 25 พ.ย. 2026) · รูปที่แนบในแชต: `รูปที่แนบ: <ชื่อไฟล์>` · ตั้งแต่ 25 พ.ย. 2026 บอกสิ่งที่ปักด้วยคำบนหน้าจอ: ชนิด (ปุ่ม, ช่อง, ช่องเลือก, ตัวเลือก, เมนู, ลิงก์, แท็บ, หัวข้อ, หัวตาราง, ช่องในตาราง, รูป, ส่วน, ข้อความ) กับคำบนนั้น, กล่องหรือหน้าต่างที่อยู่ และหน้าจอ เช่น `ช่อง "สูง" ใน "ขนาดกระจก" · หน้าจอ "รุ่นรถ"` · ครอปพื้นที่: `พื้นที่ W×H · หน้าจอ "…" · ข้อความในกรอบ "…"` · หน้าจอคือเมนูที่มี `aria-current="page"` ถ้าไม่มีใช้ `h1` ใน `main` ถ้าไม่มีใช้ชื่อแท็บ เพราะแอปหลายตัวเปลี่ยนหน้าจอโดย URL ไม่เปลี่ยน (`page_url` เป็น `/` ทุกหน้า) |
| `payload.pins[].note` | string | โน้ตต่อจุด ไม่เกิน 1,000 ตัวอักษร |
| `payload.pins[].box` | `{x,y,w,h}` | **page** coords (รวม `scrollX/Y`) หน่วย px, int |
| `payload.pins[].region_shot` | string (data URL) | `data:image/png;base64,…` ด้านยาวสุด ≤ 1600px, หรือ `""` (ไม่ส่ง SVG อีกแล้ว) |
| `payload.full_shot` | string | "" เสมอ |
| `payload.viewport` | `{w,h}` | ขนาด viewport |
| `payload.user_agent` | string | UA ของ browser |

---

## 2a. 🐞 Error category — auto-detected system errors

demo มี **2 ปุ่ม**: 💬 feedback (manual, โผล่ตลอด) และ **🐞 error** ที่ **โผล่เฉพาะตอน widget จับ error ได้** (พร้อม badge นับ). ทั้งคู่ **ยืนยันก่อนส่ง** + ยิง endpoint เดียวกัน. widget จับ error เอง 4 ทาง:

- `window.onerror` (uncaught JS) · `unhandledrejection` (promise) · **fetch ที่ตอบ 5xx** · **React error boundary** (app เรียก `window.__fittReportError(msg, stack)`)

error ที่ส่งมา = payload เดิม แต่ **`category:"error"`** + **`payload.error`** (dedup แล้ว, นับ `count`):

```jsonc
{
  "project_id": "6cb637df-…",
  "category":   "error",             // ← ปุ่ม 🐞
  "priority":   "high",              // error default high
  "note":       "TypeError: cannot read 'name' of undefined",  // = error.message
  "page_url":   "http://localhost:4432/dashboard",
  "reporter":   "",
  "payload": {
    "error": {                       // ← object ใหม่เฉพาะ category:"error"
      "message": "TypeError: cannot read 'name' of undefined",
      "stack":   "at Dashboard (Dashboard.tsx:42) …",   // ว่างได้ (บาง source ไม่มี)
      "source":  "onerror",          // "onerror" | "unhandledrejection" | "fetch" | "boundary"
      "request": { "url": "/api/courses", "method": "GET", "status": 500 }, // เฉพาะ source="fetch" (ไม่งั้น null)
      "count":   3                   // เจอ error เดียวกันกี่ครั้ง (dedup)
    },
    "viewport":   { "w": 1280, "h": 800 },
    "user_agent": "Mozilla/5.0 …"
  }
}
```

> ส่ง **1 POST ต่อ 1 error** (unique) — receiver รับเหมือน feedback ปกติ แค่ branch ที่ `category==="error"` เพื่อโชว์แยก/priority สูง. เอาไปทำ edit build (`change` = fix จาก `message` + `stack`) ได้ตรงมาก

---

## 3. ตัวอย่าง curl (ทดสอบ receiver)

```bash
curl -sS -X POST "http://172.168.1.247:3101/api/ingest/feedback" \
  -H "Content-Type: application/json" \
  -d '{
    "project_id": "6cb637df-e8ed-4d78-aa4a-f4962a47b01c",
    "category": "bug",
    "priority": "high",
    "note": "ปุ่มบันทึกกดแล้วไม่ทำงาน",
    "page_url": "http://localhost:4432/dashboard",
    "reporter": "",
    "payload": {
      "pins": [{
        "selector": "button.save",
        "label": "Save button",
        "note": "ไม่ตอบสนอง",
        "box": { "x": 120, "y": 340, "w": 200, "h": 48 },
        "region_shot": ""
      }],
      "full_shot": "",
      "viewport": { "w": 1280, "h": 800 },
      "user_agent": "curl-test"
    }
  }'
```
คาดหวัง: **HTTP 2xx** (widget อ่าน `res.ok`)

---

## 4. Receiver checklist (ฝั่ง FTC DV)

- [ ] **required:** `project_id` (uuid) + อย่างน้อย `note` **หรือ** 1 pin (widget บังคับก่อนส่ง)
- [ ] **body size limit** — `region_shot` เป็น base64 PNG ต่อ pin (ปกติหลัก KB–ร้อย KB, หน้าเต็มไปด้วยรูปอาจถึงหลาย MB) → กัน 413. แนะนำ ≥ 25MB (route ของแอปตัดที่ 25 MB อยู่แล้ว ใหญ่กว่านั้นไม่ถึง receiver)
- [ ] ตอบ **200/201** เมื่อรับสำเร็จ (ไม่งั้น widget โชว์ "ส่งไม่สำเร็จ")
- [ ] `note` อยู่ 2 ระดับ: top-level = ข้อความที่ลูกค้าพิมพ์ · `payload.pins[].note` = ต่อจุด
- [ ] เพดานของ relay และ Gateway (DV, 24 พ.ย. 2026): `note` ≤ 4,000 · pins ≤ 20 · `pins[].note` ≤ 1,000 (นับแบบ `string.length` ของ JavaScript) widget ตรวจก่อนส่งและบอกลูกค้าเป็นภาษาไทยว่าช่องไหนเกินเท่าไร ถ้า receiver ยังตอบ `422 invalid_payload` widget แปล `issues` เป็นภาษาไทย ไม่โชว์ "HTTP 422"
- [ ] route `/api/fitt-feedback` log หนึ่งบรรทัดต่อ report ที่ส่งต่อ: `[fitt-feedback] {"bytes":…,"note":<ความยาว note>,"pins":<จำนวนจุด>,"pin_note_max":<โน้ตจุดที่ยาวสุด>,"receiver":<status ที่ receiver ตอบ | "redirect" | "unreachable">}` มีแค่ขนาด ไม่มีเนื้อหาที่ลูกค้าเขียน ดูได้จาก log ของ container แอป
- [ ] validate enum: `category` ∈ {bug,feature,style} · `priority` ∈ {low,med,high}
- [ ] **ไม่ต้องเปิด CORS** — feedback มาจาก server ของแอป (route `/api/fitt-feedback`) ไม่ใช่จากเบราว์เซอร์
- [ ] เก็บ `payload` (nested) เป็น **jsonb** ทั้งก้อนได้; field บนเป็นคอลัมน์

---

## 5. หลังรับ feedback แล้ว — มี callback ไหม?

**ไม่มี callback แบบ build.** feedback เป็น POST sync → **response 2xx = ตัว ack** เอง (ไม่มีงาน async ให้รอ ต่างจาก build).

ตัวที่ callback แบบ build (`building`→`released`) คือตอนเอา feedback ไป **สั่ง edit build**:

```
widget → receiver (200 ack)  →  [FTC DV เลือก feedback ไปแก้]  →  ส่ง edit build เข้า CRN (mode:"edit")  →  build + callback ปกติ
```

feedback POST **ไม่ trigger edit build อัตโนมัติ** — FTC DV คุมเองว่า feedback ไหนเอาไปแก้ (ดู callback ของ edit build ที่ [crn-integration-contract.md](crn-integration-contract.md) §3)

---

## อ้างอิงโค้ด
- `internal/buildstep/fitt-feedback.js` — สร้าง body + `fetch(INGEST, {POST, JSON})` (~บรรทัด 491-508)
- `internal/buildstep/feedback.go` — inject `<script>` เข้า `app/layout.tsx` (`data-ingest="/api/fitt-feedback"`) + เขียน `app/api/fitt-feedback/route.ts` ที่ส่งต่อไป `FITT_FEEDBACK_URL`
- `internal/buildstep/dockerbuild.go` — `FITT_FEEDBACK_URL` อยู่ใน `DemoEnvExample` (env contract ที่ callback ส่งไป)
