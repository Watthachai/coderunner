# ผู้ช่วย AI ในหน้าต่าง 💬 (23 พ.ย. 2026)

ลูกค้ามักขอแก้เป็นประโยคคำถาม เช่น "ย้ายปุ่มบันทึกไปไว้ใต้ตารางได้ไหม" แล้ว build ตอบว่า "ทำได้ครับ" โดยไม่ได้แก้ ในหน้าต่าง 💬 ลูกค้าจึงคุยกับผู้ช่วย AI ได้ ผู้ช่วยถามกลับเมื่อข้อมูลไม่พอ แล้วร่างคำขอแก้เป็นประโยคสั่ง เช่น "ย้ายปุ่ม "บันทึก" ไปไว้ใต้ตารางรายการ" ร่างนั้นจะไปเติมในฟอร์มเดิม ลูกค้าตรวจหรือแก้ได้ก่อนกดส่ง และส่งเป็น feedback ปกติ ส่วนที่ส่งออกไปไม่เปลี่ยน รูปที่ลูกค้าแนบในแชตส่งไปกับ feedback ด้วย เป็น pin รูปแบบเดิม (`selector: "region"`, `label: "รูปที่แนบ: <ชื่อไฟล์>"`, PNG ด้านยาวไม่เกิน 1600px) ส่วนเอกสาร (PDF, Excel, Word, ข้อความ) ให้ AI อ่านอย่างเดียว ไม่ได้ส่งไปกับ feedback AI จะใส่รายละเอียดที่ทีมต้องใช้ลงในคำขอแก้แทน

- **เปิดใช้:** ตั้ง `FITT_FEEDBACK_AI_URL` ใน env ของแอป ถ้าไม่ตั้ง หน้าต่างจะเป็นฟอร์มแบบเดิม
- **ใครเรียก AI:** server ของแอปเป็นคนเรียก ผ่าน route `/api/fitt-feedback?op=assist` เบราว์เซอร์ไม่เห็นทั้ง URL และ key
- **🎤:** ใช้ตัวแปลงเสียงเป็นข้อความของเบราว์เซอร์ ภาษาไทย (`th-TH`) ปุ่มขึ้นเฉพาะเบราว์เซอร์ที่รองรับ เช่น Chrome, Edge และ Safari ใน Chrome เสียงจะถูกส่งไปแปลงที่ Google
- **ถามให้ครบก่อนร่าง (25 พ.ย. 2026):** ลูกค้าเป็นเจ้าของธุรกิจ ไม่ใช่ dev และมักเขียนสั้น เช่น "เปลี่ยนเป็น กว้าง xยาว" (NTC build 9) ผู้ช่วยต้องรู้ 3 อย่างก่อนร่าง คือหน้าจอ, สิ่งที่จะแก้ด้วยคำบนหน้าจอ (ปุ่ม ช่อง เมนู ตาราง เอกสาร) และให้เป็นแบบไหน ห้ามเดาชื่อที่ลูกค้าไม่ได้บอก ของใหม่ (เอกสาร รายงาน เมนู) ต้องถามว่ามีอะไรบ้าง ร่างแต่ละบรรทัดขึ้นต้นด้วยหน้าจอ เช่น `หน้าจอรุ่นรถ: เปลี่ยนชื่อช่อง "สูง" เป็น "ยาว"` ส่วน `context.page` มีชื่อหน้าจอต่อท้าย และจุดที่ปักบอกด้วยคำบนหน้าจอ (ดู `docs/feedback-widget-payload.md`)

## AI ของ fittcore แต่ละไซต์ (ai-proxy, 14 ธ.ค. 2026)

fittcore ของแต่ละไซต์มี AI ของตัวเองแบบ OpenAI (Sarunporn, 5 ธ.ค. 2026) ถ้าตั้ง `FITT_FEEDBACK_AI_MODEL` route ของแอปจะเรียก AI นั้นเอง ไม่ผ่าน CRN ถ้าไม่ตั้ง route จะเรียกตัวเชื่อมของ CRN แบบเดิม

- **env ของแอป:**
  - `FITT_FEEDBACK_AI_URL`: base URL ของ ai-proxy เช่น `http://172.168.1.222:3100/api/companies/<company>/ai-proxy/v1`
  - `FITT_FEEDBACK_AI_KEY`: key ของไซต์นั้น (secret)
  - `FITT_FEEDBACK_AI_MODEL=fittcore-chat`
  - restart เท่านั้น แต่แอปต้องเป็น build ที่ทำหลัง 14 ธ.ค. 2026
- **คำขอ:** `POST {FITT_FEEDBACK_AI_URL}/chat/completions` พร้อม `Authorization: Bearer <key>` และ body `{model, messages, stream: false}` ไม่เรียกที่อื่น (ไม่มี embeddings, `/models`, `/responses`)
- **system message:** คำสั่งของ CRN, รูปแบบคำตอบ (JSON Schema ของ `{reply, draft}`), หน้า และ pin
- **ข้อความในแชต:** แต่ละข้อความเป็น `content` ลูกค้าพูดก่อนและพูดท้ายเสมอ ข้อความฝั่งเดียวกันที่ติดกันรวมเป็นข้อความเดียว
- **ไฟล์ (14 ธ.ค. 2026):**
  - รูป (png, jpeg, webp รวมรูปของจุดที่ปัก) ส่งเป็น `image_url` (data URL)
  - PDF, Word (.docx), Excel (.xlsx) ส่งเป็น `file` (`filename`, `file_data` เป็น data URL)
  - ไฟล์ละไม่เกิน 10 MiB และทั้งคำขอไม่เกิน 20 MiB รวม base64 และประวัติแชตแล้ว
    - route รับจากเบราว์เซอร์ได้ไม่เกิน 14 MiB ทั้งก้อน คำขอที่ส่งต่อให้ AI จึงไม่ถึง 20 MiB
    - widget ให้แนบรวมกันได้ไม่เกิน 9 MB
  - ไฟล์ข้อความ (txt, csv) และไฟล์ที่เกิน 10 MiB ไม่ส่งให้ AI
    - route บอกลูกค้าว่า AI ไม่ได้อ่านไฟล์ไหน
    - route บอก AI ว่ามีไฟล์ที่มันเปิดไม่ได้ ให้ถามลูกค้าแทนการเดา
  - ถ้า AI ตอบ 400, 413, 415 หรือ 422:
    - route ส่งใหม่โดยไม่มีเอกสาร
    - ถ้ายังไม่รับ ส่งใหม่โดยไม่มีรูป
    - แล้วบอกลูกค้าว่า AI ไม่ได้อ่านไฟล์ไหน
  - พอแนบเอกสารไฟล์แรกในแชต widget จะเตือนครั้งเดียวว่าไฟล์ทั้งไฟล์จะถูกส่งให้ระบบ AI และเนื้อหาที่ซ่อนอยู่ (ชีตหรือแถวที่ซ่อน คอมเมนต์) อาจถูกส่งไปด้วย
  - ข้อความที่ผู้ใช้เห็นไม่เอ่ยชื่อผู้ให้บริการ AI
- **คำตอบ:**
  - อ่าน `choices[0].message.content` เป็น JSON `{reply, draft}` รับ JSON ที่อยู่ใน code fence หรือต่อท้ายข้อความ 1 บรรทัดด้วย
  - ถ้าไม่ใช่ JSON แสดงข้อความนั้นเป็น reply และไม่มี draft
  - draft ที่ category หรือ priority ไม่ตรงกับฟอร์ม ใช้ `feature` / `med` แทน แต่เก็บข้อความไว้
- **ข้อความไทยเมื่อ AI ไม่ตอบ:**
  - 401/403: ระบบ AI ไม่รับ key ของแอปนี้
  - 429: มีการใช้ผู้ช่วย AI มาก ให้รอสักครู่
  - 5xx หรือติดต่อไม่ได้: ระบบ AI ขัดข้องชั่วคราว
  - ไม่ส่งข้อความของ AI ต่อ เพราะอาจมีบางส่วนของ key
  - ตัวเชื่อมของ CRN ใช้ข้อความชุดเดียวกัน
- **log ของแอป:** มีบรรทัด `[fitt-feedback] {"assist":"ai",...}` เฉพาะตอนที่ AI ไม่รับหรือไม่ตอบ มีแค่เลขสถานะและจำนวนไฟล์ ไม่มี key และไม่มีสิ่งที่ลูกค้าเขียน
- **ใครต่อถึง AI:** server ของแอปที่ไซต์นั้นเป็นคนเรียก เครื่องที่รันแอปจึงต้องต่อถึง base URL ได้ CRN ไม่ได้อยู่ระหว่างทาง

## ตัวเชื่อมของ CRN (Gemini, 24 พ.ย. 2026)

CRN มีตัวเชื่อมให้แล้วที่ `/feedback-ai` ของ server CRN (`internal/aiassist`) ถาม Gemini (`CRN_GEMINI_MODEL`, ค่าเริ่ม `gemini-3.1-flash-lite`) ผ่าน `generateContent` ตามสัญญาข้างล่าง

- แอปตั้ง `FITT_FEEDBACK_AI_URL=http://172.168.1.171:8080/feedback-ai` และ `FITT_FEEDBACK_AI_KEY=<key ของแอป>` แล้ว restart ไม่ต้อง build ใหม่ ถ้าแอปมี route ตั้งแต่ 462ae7d
- key อยู่ในไฟล์บนเครื่อง build อ่านใหม่ทุกคำขอ เพิ่ม เปลี่ยน หรือถอน key ไม่ต้อง restart CRN:
  - `~/crn-secrets/gemini-key`: API key ของ Gemini
  - `~/crn-secrets/feedback-ai-keys/<ไซต์>`: key ของแต่ละไซต์ที่แอปส่งมาเป็น Bearer หนึ่งไฟล์ต่อหนึ่งไซต์ ชื่อไฟล์คือชื่อไซต์ (DV ขอแยก key รายไซต์ จะได้ถอนทีละไซต์ได้ 25 พ.ย. 2026) ถอน key ของไซต์ไหนก็ลบไฟล์นั้น ไฟล์ที่ชื่อขึ้นต้นด้วย `.` ไม่นับ
  - `~/crn-secrets/feedback-ai-key`: key แรกที่ใช้ร่วมทุกแอป ยังใช้ได้จนกว่าจะลบไฟล์ (log เป็นไซต์ `shared`)
  - สร้าง key ของไซต์ใหม่: `umask 077; mkdir -p ~/crn-secrets/feedback-ai-keys; openssl rand -hex 32 > ~/crn-secrets/feedback-ai-keys/ntc` (ไม่ต้องพิมพ์ key ออกจอ)
- ถ้ายังไม่มี key ของ Gemini หรือไม่มี key ของแอปเลยสักตัว ตอบ 503 และไม่ถาม Gemini ส่วน key ของแอปที่ผิดหรือถอนแล้วจะได้ 401
- log มีแค่สถานะ ชื่อไซต์ เวลา จำนวนข้อความและจำนวนไฟล์ ไม่มี key และไม่มีสิ่งที่ลูกค้าเขียนหรือแนบ
- ถาม AI Router แทน Gemini ได้ (26 พ.ย. 2026): AI Router ของออฟฟิศเป็น `/chat/completions` แบบ OpenAI ตั้งใน `.env` ของ CRN แล้ว restart
  - `CRN_AI_ROUTER_URL=http://172.168.1.208:4000/v1` (ไม่ตั้ง = ถาม Gemini เหมือนเดิม), `CRN_AI_ROUTER_MODEL` (ค่าเริ่ม `fittcore-auto-crn`)
  - `CRN_AI_ROUTER_SITES=ntc`: ไซต์ที่ถาม router (ชื่อไซต์ = ชื่อไฟล์ key ใน `feedback-ai-keys`) ไซต์อื่นถาม Gemini เหมือนเดิม ไม่ตั้ง = ไม่มีไซต์ไหนถาม router · router ของ NTC ใช้ได้เฉพาะแอปของ NTC (Sarunporn 26 พ.ย. 2026) ไม่เกิน 20 คำขอต่อนาที
  - key ของ router อยู่ที่ `~/crn-secrets/ai-router-key` (`CRN_AI_ROUTER_KEY_FILE`) ใส่ด้วย `read -s` ไม่พิมพ์ออกจอ ส่งเป็น `Authorization: Bearer`
  - รูปส่งเป็น `image_url` (data URL), PDF เป็น `file` (`file_data`), ไฟล์ข้อความเป็นข้อความ, Excel กับ Word แปลงเป็นข้อความเหมือนเดิม, คำตอบขอเป็น `response_format: json_schema` และไม่ส่ง `max_tokens` ให้ router เลือกเอง
  - router ตอบ 401/403 log แค่เลขสถานะ ไม่เก็บข้อความของ router เพราะอาจมีบางส่วนของ key

## สิ่งที่ตัวเชื่อม AI ต้องรับ

แอปส่ง `POST` ไปที่ `FITT_FEEDBACK_AI_URL` เป็น JSON ถ้าตั้ง `FITT_FEEDBACK_AI_KEY` ไว้ จะใส่ `Authorization: Bearer <key>` ไปด้วย รอคำตอบนานสุด 30 วินาที และไม่ตาม redirect

```json
{
  "instructions": "You help a customer of this web app tell its team what they want changed. ...",
  "messages": [
    { "role": "user", "text": "ย้ายปุ่มบันทึกไปไว้ใต้ตารางได้ไหม" },
    { "role": "assistant", "text": "อยากให้ไปอยู่ใต้ตารางรายการ หรือมุมขวาล่างของหน้าครับ" },
    { "role": "user", "text": "ใต้ตารางรายการ" }
  ],
  "context": { "page": "/deals", "pins": ["ปุ่มบันทึก — อันนี้"] },
  "files": [
    { "name": "เมนูใหม่.pdf", "type": "application/pdf", "data": "JVBERi0xLjQK…" },
    { "name": "จุดที่ 1.png", "type": "image/png", "data": "iVBORw0KGgo…" }
  ],
  "schema": { "type": "object", "properties": { "reply": {}, "draft": {} }, "required": ["reply"] }
}
```

- `files` คือรูปและเอกสารที่ลูกค้าแนบในแชต (📎 หรือวางรูปที่แคปไว้) และรูปของจุดที่ปักหรือครอปบนหน้า (ชื่อ "จุดที่ N.png") `data` เป็น base64 ส่งมาครบทุกรอบของการคุย เพราะตัวเชื่อมไม่ต้องจำอะไร
  - ชนิดที่ส่งได้: `image/png`, `image/jpeg`, `image/webp`, `application/pdf`, `text/plain`, `text/csv`, Excel (`.xlsx`, `application/vnd.openxmlformats-officedocument.spreadsheetml.sheet`) และ Word (`.docx`, `application/vnd.openxmlformats-officedocument.wordprocessingml.document`) ตั้งแต่ 24 พ.ย. 2026 ส่วน `.doc`, `.xls` และ PowerPoint หน้าต่างจะบอกให้ลูกค้าบันทึกเป็น `.docx`, `.xlsx` หรือ PDF ก่อน
  - Gemini อ่านไฟล์ Excel กับ Word ตรงๆ ไม่ได้ ตัวเชื่อมของ CRN จึงแปลงเป็นข้อความก่อน: Excel ทุก sheet เป็น CSV, Word เป็นย่อหน้า และแถวในตารางเป็น "ช่อง | ช่อง" ได้ไม่เกิน 60,000 ตัวอักษรต่อไฟล์ ตัวเชื่อมอื่นต้องแปลงเองแบบเดียวกัน
  - ไม่เกิน 10 ไฟล์ รวมกันไม่เกินประมาณ 9 MB ก่อนเข้ารหัส base64 ทั้งคำขอไม่เกิน 14 MB
  - สำหรับ Gemini ใส่แต่ละไฟล์เป็น `inlineData` (`mimeType` = `type`, `data` = `data`) ในข้อความของลูกค้าข้อความล่าสุด

- `instructions` เป็นคำสั่งของ CRN ให้ส่งต่อให้โมเดลเป็น system instruction ตามที่ได้รับ ไม่ต้องแต่งเพิ่ม
  - ตั้งแต่ 26 พ.ย. 2026 ตัวเชื่อมของ CRN ต่อท้าย `instructions` ด้วยกฎของ CRN เอง: ห้ามเดาว่าระบบทำงานอย่างไร (ส่งอะไร ไปที่ไหน เมื่อไร) ถ้าหน้าจอ จุดที่ปัก หรือไฟล์ไม่ได้บอก ให้ตอบว่าไม่ทราบแล้วชวนลูกค้าเขียนเป็นคำขอ แอปที่ build ก่อนหน้านี้จึงได้กฎนี้ด้วยโดยไม่ต้อง build ใหม่ (ที่ NTC แชตเคยตอบว่ารหัสทดสอบจะส่งทางอีเมล ซึ่ง Film Job ไม่มี) ตัวเชื่อมอื่นต้องต่อท้ายแบบเดียวกัน
- `schema` คือรูปแบบคำตอบ สำหรับ Gemini ใส่เป็น `responseSchema` พร้อม `responseMimeType: "application/json"`
- `messages` มีได้สูงสุด 20 ข้อความ ข้อความละไม่เกิน 2,000 ตัวอักษร `role` เป็น `user` (ลูกค้า) หรือ `assistant` (ผู้ช่วย) เท่านั้น สำหรับ Gemini ให้แปลง `assistant` เป็น `model`

## สิ่งที่ตัวเชื่อม AI ต้องตอบ

ตอบ `200` เป็น JSON:

```json
{ "reply": "สรุปคำขอให้แล้วครับ ตรวจแล้วกดส่งได้เลย",
  "draft": { "text": "ย้ายปุ่ม \"บันทึก\" ไปไว้ใต้ตารางรายการ", "category": "feature", "priority": "med" } }
```

- `reply` เป็นข้อความถึงลูกค้า ต้องมี และยาวไม่เกิน 4,000 ตัวอักษร
- `draft` เป็น `null` ถ้ายังไม่รู้ว่าจะแก้อะไร
  - `category` เป็น `bug`, `feature` หรือ `style`
  - `priority` เป็น `low`, `med` หรือ `high`
  - `text` ห้ามว่าง
- คำตอบที่ผิดรูปแบบ แอปจะไม่ส่งต่อให้ลูกค้า (ตอบ 502 `bad_answer`)
- ถ้าเรียกไม่ถึง ตอบไม่ใช่ 2xx หรือ redirect แอปจะตอบ 502 `ai_unreachable` หน้าต่างจะบอกลูกค้าให้ลองใหม่ หรือกด "เขียนคำขอเอง"

ลองตัวเชื่อมแบบเดียวกับที่แอปเรียก:

```bash
curl -s -X POST "$FITT_FEEDBACK_AI_URL" -H "content-type: application/json" -H "authorization: Bearer $FITT_FEEDBACK_AI_KEY" \
  -d '{"instructions":"ตอบเป็นภาษาไทย","messages":[{"role":"user","text":"ย้ายปุ่มบันทึกไปไว้ใต้ตารางได้ไหม"}],"context":{"page":"/","pins":[]},"schema":{"type":"object","properties":{"reply":{"type":"string"}},"required":["reply"]}}'
```

## เมื่อแอปไหนจะได้

route และ widget เป็นของ CRN และ CRN ใส่ใหม่ให้ทุก build แอปจะมีผู้ช่วยตั้งแต่ build ถัดไป และต้องตั้ง `FITT_FEEDBACK_AI_URL` ใน env ของแอปนั้น (และ `FITT_FEEDBACK_AI_KEY` ถ้าตัวเชื่อมต้องใช้) CRN ใส่ทั้งสองตัวใน `crn.runtime.json` ให้เอง ทั้งคู่เป็น required: no ส่วน key เป็น secret
