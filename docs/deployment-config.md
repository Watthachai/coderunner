# CRN Deployment & Config — env ทั้งหมด + deploy เครื่องลูกค้า

> **ทุก host/URL เป็น env ล้วน — ไม่มี IP hardcode ในโค้ด.** Deploy เครื่องใหม่ = แก้ `.env` อย่างเดียว ไม่ต้องแตะโค้ด/build ใหม่.

---

## Flow — ใครยิงหาใคร (+ env knob)

```
[FBD studio :3000]
  │ POST /api/fittcore  (proxy ฝั่ง server, กัน URL/key หลุด client)
  │   ├─ prod:  FITTCORE_GATEWAY_URL /v1/ingest        (+ FITTCORE_GATEWAY_API_KEY)
  │   └─ local: FITTCORE_DIRECT_CRN_URL /internal/projects   (ข้าม gateway; dev เท่านั้น)
  ▼
[CRN backend :8080]  materialize → claude → git push (CRN_GIT_REMOTE)
  │
  ├─(A) เขียนผลลง build_events (DB กลาง)      ◄── FITTCORE/consumer อ่านที่นี่
  │        env: CRN_CENTRAL_DATABASE_URL (ว่าง = ใช้ CRN_DATABASE_URL)
  │        port: 5433 (host) → 5432 (container)
  │
  └─(B) ยิง HTTP callback → CRN_FTC_DV_CALLBACK_URL   ◄── "ยิงกลับ FITTCORE"
           (+ CRN_FTC_DV_CALLBACK_TOKEN)  best-effort: ต่อไม่ติด = log แล้วปล่อย

[Dashboard :3000, launchd com.fitt.crn-dashboard: next start, `make dashboard-install`] → derive backend = <browser-host>:8080 เอง (ไม่ต้อง config; บน Mac mini ตอนนี้ frontend/.env.local ตั้ง NEXT_PUBLIC_CRN_API=http://172.168.1.171:8080)
```

**รับผล build มี 2 ทาง (ใช้คู่กันได้):** (A) อ่าน `build_events` จาก DB กลาง = แหล่งความจริงเสมอ · (B) HTTP callback = ตัวเสริม เปิดเมื่อ set `CRN_FTC_DV_CALLBACK_URL`

---

## เครื่องในระบบ (ตรวจสดเมื่อ 2026-09-01)

| IP | ชื่อเรียก | รันอะไร | ยืนยันยังไง |
|---|---|---|---|
| `172.168.1.175` | **M1** (MacBook) | dev — checkout ของ CRN/FBD | `ipconfig getifaddr en0` |
| `172.168.1.168` | **M5** (MacBook) | dev — มีแค่ `fitt-builder-v2` | ping ตอบ · `:3000` ยังไม่ได้รัน |
| `172.168.1.171` | **macagents** (Mac mini) | **CRN ตัวจริง** `:8080` · dashboard `:3000` (launchd) · Postgres `:5433` · PostgREST `:3010` · Mongo `:27017` | `/healthz` คืน `{"build":{"revision":…},"status":"ok"}` |
| `172.168.1.167` | FITTCORE **Gateway** | `:8080` | `/healthz` คืน `{"requestId":…,"code":200,"success":true}` |
| `172.168.1.247` | FTC DV / FITTCORE | `:3101` | ตอบ HTTP 200 |
| `172.168.1.234` | GitLab registry | `:5050/fitt/demos` | tag ของ image ที่ push |

> ⚠️ **`.167` กับ `.171` ใช้ port 8080 เหมือนกันแต่คนละบริการ** — ชี้ผิดตัวแล้วจะได้ HTTP 200 เหมือนกันทั้งคู่ ไม่มีอะไรฟ้อง แยกด้วยหน้าตาของ `/healthz`: CRN มี field `build.revision`, Gateway มี `requestId`
>
> `FITTCORE_GATEWAY_URL` ต้องชี้ **`.167`** · `FITTCORE_DIRECT_CRN_URL` ต้องชี้ **`.171`** (หรือ `localhost` ถ้ารันเครื่องเดียวกัน) — สลับกันเมื่อไหร่ build จะเงียบโดยไม่มี error

---

## จุด config ทั้งหมด (env)

| box | env | หน้าที่ |
|---|---|---|
| **FBD** | `FITTCORE_GATEWAY_URL` / `FITTCORE_GATEWAY_API_KEY` | ยิง build ผ่าน gateway (prod) |
| | `FITTCORE_DIRECT_CRN_URL` | ยิงตรง CRN (dev/local) — **prod ลบทิ้ง** |
| **CRN** | `CRN_LISTEN_ADDR` | backend listen (`:8080`) |
| | `CRN_DATABASE_URL` | store DB |
| | `CRN_CENTRAL_DATABASE_URL` | DB กลาง (build_events); ว่าง = ใช้ store DB |
| | `CRN_FTC_DV_CALLBACK_URL` / `_TOKEN` | HTTP callback ไป FITTCORE |
| | `CRN_FEEDBACK_INGEST_URL` | PostgREST feedback ingest (`:3010`) |
| | `CRN_PUSH_CREDENTIAL_DIR` | ที่วาง token ของจุดพักก่อน push สำหรับโปรเจกต์ที่มีรายการค่าต้องห้าม (default `$HOME/crn-secrets/push`, ดู `internal/jobs/pushwindow.go`) |
| | `CRN_GIT_REMOTE` | git push target (ว่าง = skip push) |
| | `CRN_MAX_CONCURRENT_BUILDS` | build พร้อมกันได้กี่ตัว (default `5`, ต่ำสุด `1`) |
| | `CRN_CLAUDE_MODEL` | model ที่ build ใช้ (default `claude-opus-5-6` = Opus ล่าสุด; `claude-sonnet-5` ถูกกว่า) |
| | `CRN_MONGO_URL` | Mongo |
| **Dashboard** | `NEXT_PUBLIC_CRN_API` | **ปล่อยว่าง** = derive จาก browser host เอง |

---

## Build พร้อมกันได้กี่ตัว (`CRN_MAX_CONCURRENT_BUILDS`)

CRN รัน build **หลายโปรเจคพร้อมกัน** โดยมีกฎ 2 ชั้น

| ชั้น | กฎ | บังคับด้วย |
|---|---|---|
| ความถูกต้อง | **1 build ต่อ 1 โปรเจค** — build ของโปรเจคเดียวกันใช้ workDir/repo/image tag ร่วมกัน ห้ามทับ | advisory lock ต่อ project + unique index `uq_jobs_one_building_per_project` |
| ทรัพยากร | **รวมกันไม่เกิน N ตัว** ทั้งเซิร์ฟเวอร์ | `CRN_MAX_CONCURRENT_BUILDS` (default 5) |

คนละโปรเจคไม่แชร์อะไรกันเลย → ขนานได้เต็มที่ ส่วนที่ต้องระวังคือ **step docker**: build เป็น `--platform linux/amd64` ถ้า host เป็น ARM (Mac) จะ emulate ผ่าน QEMU ซึ่งกินซีพียูหนัก

ปรับจูน — แก้ `.env` แล้ว `make restart` พอ **ไม่ต้อง rebuild**

- คิวยาว เครื่องยังว่าง → เพิ่มเลข
- ช่วง docker ช้าผิดปกติ / เครื่องหน่วง / swap → ลดเป็น 3 หรือ 2
- ตั้ง `1` = พฤติกรรมเดิม (ทีละตัว)

> งานไม่เคยหาย: ถ้า slot เต็ม job ยัง `queued` อยู่ แล้ว build ที่เสร็จก่อนจะดึงคิวถัดไปเอง

**ตั้งแต่ 23 พ.ย. 2026 ไม่มี build ไหนรอ build อื่น** (ผู้ดูแล CRN ตัดสินใจ)
- build ของโปรเจกต์ลูกค้า (image ไป `fitt/ftcdv-uat`) รันพร้อมกันได้ ไม่ต้องรอคิวทีละอันแล้ว
- ตอน push ไม่รอให้ build อื่นจบ และตัวช่วย push (`crn-push`) push ได้แม้ agent ตัวอื่นยังรันอยู่ ข้อเสียคือระหว่างนั้น agent ตัวไหนบนเครื่องก็เรียกตัวช่วย push เพื่อเพิ่ม tag ใหม่เองได้ (tag ที่มีอยู่แล้วยังเขียนทับไม่ได้)
- ถ้ามี build อื่นรันอยู่ ณ จุดใดก็ตามตั้งแต่ build นี้เริ่ม build นี้จะไม่หยุด process ไม่ลบ container และไม่เทียบสภาพเครื่อง เพราะแยกไม่ออกว่าเป็นของ build ไหน ใน trace จะมีบรรทัด "Other builds ran beside this one"
- ถ้ารันอยู่ตัวเดียว ทำครบเหมือนเดิม
- ทางที่ operator ส่ง token ให้ (push window) ยังห้ามเปิดถ้ามี build อื่นรันด้วย เพราะ token จะอยู่ในไฟล์ที่ agent ตัวอื่นอ่านได้ ตอนนี้ไม่มีโปรเจกต์ไหนใช้ทางนี้ ทุก registry ไปทางตัวช่วย push
- build ลูกค้าที่ push ไป GitLab project เดียวกันจะผลัดกันทีละตัว ตั้งแต่อ่านรายการ tag ก่อน push จนอ่านซ้ำหลัง push ใช้เวลาแค่ช่วง push

**deploy ครั้งแรกต้อง `make migrate` ก่อน `make restart`** (migration `0011` สลับ unique index จากราย org เป็นราย project) · เทสว่าใช้ได้จริง: [test-scripts/concurrent-builds.md](./test-scripts/concurrent-builds.md)

---

> ย้าย CRN ไปเครื่องใหม่: [moving-machines.md](./moving-machines.md) — copy โฟลเดอร์อย่างเดียวไม่พอ ฐานข้อมูลอยู่ใน docker volume ไม่ได้อยู่ในโฟลเดอร์

## Preset A — ลูกค้า 1 เครื่อง (แนะนำ · ปกติสุด)

ทุก service รันบนเครื่องเดียวกัน → **`localhost` ล้วน → ไม่มี LAN IP** → ทุกเครื่องลูกค้าใช้ `.env` ก้อนเดียวกันเป๊ะ ไม่ต้องแก้ต่อเครื่อง

```bash
# FBD .env
FITTCORE_DIRECT_CRN_URL=http://localhost:8080     # ยิงตรง CRN บนเครื่องเดียวกัน
# (ไม่ต้องมี GATEWAY_URL ถ้าไม่ผ่าน gateway)

# CRN .env
CRN_LISTEN_ADDR=:8080
CRN_DATABASE_URL=postgres://crn:<pw>@localhost:5433/crn?sslmode=disable
CRN_FTC_DV_CALLBACK_URL=http://localhost:3101/api/ingest/crn/callback
CRN_FEEDBACK_INGEST_URL=http://localhost:3010/feedback_requests
```

## Preset B — docker-compose เดียว (แยก container)

ยิงกันด้วย **service name** (docker resolve เอง) แทน IP/localhost:

```bash
# CRN .env (ใน compose)
CRN_DATABASE_URL=postgres://crn:<pw>@postgres:5432/crn?sslmode=disable
CRN_FTC_DV_CALLBACK_URL=http://fittcore:3101/api/ingest/crn/callback
# FBD
FITTCORE_DIRECT_CRN_URL=http://crn:8080
```

## Preset C — แยกหลายเครื่องจริง

ใช้ **hostname/DNS** แทน IP → ย้ายเครื่อง/เปลี่ยน IP แก้ที่ DNS ที่เดียว ไม่ต้องไล่แก้ env:

```bash
CRN_FTC_DV_CALLBACK_URL=http://fittcore.company.local:3101/api/ingest/crn/callback
FITTCORE_GATEWAY_URL=http://gateway.company.local:8080
```

> **หลักการ:** อย่า hardcode IP ใน `.env` ถ้าเลี่ยงได้ — เรียงลำดับความทน: `localhost` (เครื่องเดียว) > docker service name > DNS hostname > IP (ท้ายสุด). ที่ตอนนี้เต็มไปด้วย `172.168.1.x` เพราะ **dev กระจาย 3 ส่วน 3 เครื่อง** — deploy จริงมักยุบเหลือ Preset A.

---

## เช็คว่า deploy ลงจริง (build version)

CRN ฝัง git revision + build time ไว้ใน binary (จาก `go build` อัตโนมัติ) — ใช้ยืนยันว่าเครื่องนั้นรัน commit ไหน หลัง `git pull` + restart:

- **ตอน boot** log บรรทัด `starting CRN` มี field `revision` / `built` / `modified`
- **จากเครื่องอื่น** `curl http://<crn-host>:8080/healthz` →
  ```json
  { "status": "ok", "build": { "revision": "4f1477e", "time": "2026-07-21T…Z", "modified": false } }
  ```
  เทียบ `revision` กับ `git rev-parse --short=7 HEAD` (หรือ commit ที่ตั้งใจ deploy). `modified: true` = build จาก working tree ที่ยังไม่ commit

---

## Read-only DB user สำหรับ consumer (FITTCORE / ทีมอื่น)

อย่าส่ง superuser `crn` ให้ consumer. สร้าง role อ่านอย่างเดียว (mark ได้เฉพาะ `notified_ftcdv`):

```sql
CREATE ROLE ftcdv LOGIN PASSWORD '<ตั้งรหัส>';
GRANT CONNECT ON DATABASE crn TO ftcdv;
GRANT USAGE  ON SCHEMA public TO ftcdv;
GRANT SELECT ON build_events TO ftcdv;
GRANT UPDATE (notified_ftcdv) ON build_events TO ftcdv;
```

Consumer ต่อด้วย: `postgres://ftcdv:<รหัส>@<crn-host>:5433/crn?sslmode=disable`
แล้ว consume ตาม [crn-integration-contract.md](./crn-integration-contract.md) §2 (`LISTEN build_events` หรือ poll `WHERE notified_ftcdv=false`).

> **security:** `?sslmode=disable` = trust network ปลายทาง — ใช้เฉพาะ LAN ที่เชื่อถือได้ / อย่า expose `:5433` ออก public. Production จริงควรเปิด TLS + จำกัด `pg_hba.conf`/firewall ตาม IP consumer.
