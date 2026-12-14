/*!
 * fitt-feedback — the in-demo feedback widget CRN injects into every build.
 * Self-contained, framework-agnostic, Shadow-DOM isolated. Lets a demo tester
 * pin elements on the live page (CSS selector + bounding box + a PNG
 * "screenshot"), pick a category/priority, describe the change, and POST it to
 * data-ingest: a Next app's own /api/fitt-feedback route, which sends it on to
 * FITT_FEEDBACK_URL, or for a static page the receiver itself.
 *
 * Config comes from this script tag's dataset:
 *   <script data-project="<uuid>" data-ingest="/api/fitt-feedback" data-tickets="/api/fitt-feedback"> ...
 *
 * data-tickets adds the 📋 window: the customer logs in to fittcore, sees this job's
 * tickets and sends the ones they pick on to DV's fittcore (the central base), as
 * fittcore's own page does. The route passes on the customer's token; see feedback.go.
 */
(function () {
  "use strict";

  // document.currentScript is set for a parser-inserted <script> (the inline
  // HTML case), but is null when a framework (React/Next) inserts the external
  // <script> itself — fall back to finding our tag by its marker attribute.
  var script =
    document.currentScript ||
    document.querySelector("script[data-fitt-feedback]");
  var cfg = (script && script.dataset) || {};
  var PROJECT = cfg.project || "";
  var INGEST = cfg.ingest || "";
  // The 📋 ticket window, through the app's own route (a Next app's /api/fitt-feedback);
  // a static page has no server to call fittcore for it, so it goes without.
  var TICKETS = cfg.tickets || "";
  // own is whether url is this app's own route, which takes a post only with the mark
  // X-Fitt-Feedback (no page elsewhere can add it); an ingest address elsewhere (an app
  // that is not Next) never agreed to the header, so it goes unmarked.
  function own(url) {
    try { return new URL(url, location.href).origin === location.origin; } catch (e) { return false; }
  }
  function jsonHeaders(url) {
    var h = { "Content-Type": "application/json" };
    if (own(url)) h["X-Fitt-Feedback"] = "1";
    return h;
  }
  if (!INGEST) {
    console.warn("[fitt-feedback] no data-ingest URL — widget disabled");
    return;
  }

  var GREEN = "#58cc02";
  var pins = []; // { selector, label, note, box, region_shot }
  var shots = []; // pin pictures still being painted; sending waits for them
  var pointing = false;
  var cropOverlay = null,
    cropRect = null,
    cropStart = null;
  var category = "feature";
  var priority = "med";

  // --- element capture --------------------------------------------------------

  function cssEscape(s) {
    return window.CSS && CSS.escape ? CSS.escape(s) : String(s).replace(/[^a-zA-Z0-9_-]/g, "\\$&");
  }

  // A reasonably stable CSS selector path for an element (id short-circuits).
  function cssPath(el) {
    if (!el || el.nodeType !== 1) return "";
    var path = [];
    while (el && el.nodeType === 1 && path.length < 6) {
      var sel = el.nodeName.toLowerCase();
      if (el.id) {
        path.unshift(sel + "#" + cssEscape(el.id));
        break;
      }
      if (el.classList && el.classList.length) {
        sel += "." + cssEscape(el.classList[0]);
      }
      var parent = el.parentNode;
      if (parent && parent.children) {
        var same = Array.prototype.filter.call(parent.children, function (c) {
          return c.nodeName === el.nodeName;
        });
        if (same.length > 1) {
          sel += ":nth-of-type(" + (Array.prototype.indexOf.call(same, el) + 1) + ")";
        }
      }
      path.unshift(sel);
      el = parent;
    }
    return path.join(" > ");
  }

  // --- what the customer pointed at ----------------------------------------------
  // NTC build 9 (23 Nov 2026): every report said "Page: /", because the app changes
  // screens without changing its address, and pins said "div.relative", because
  // Tailwind gives every element a class. The builder guessed which field and which
  // menu the owner meant. A pin now names what a person sees on the screen: the
  // button, field, menu or text by its words, the window or box it is in, and the
  // screen. DV's change request carries the label to the builder as it is.
  // DV's relay and Gateway at a customer's site take a label of at most 200 characters and
  // turn the whole report away when one is longer (Jidapa, 25 Nov 2026).
  var LABEL_MAX = 200;
  var HEADINGS = "h1,h2,h3,h4,h5,h6,legend,[role=heading]";
  // words is s in one line, cut to max characters, never through an emoji.
  function words(s, max) {
    s = String(s == null ? "" : s).replace(/\s+/g, " ").trim();
    max = max || 40;
    if (s.length <= max) return s;
    var cut = max - 1, c = s.charCodeAt(cut - 1);
    if (c >= 0xd800 && c <= 0xdbff) cut--;
    return s.slice(0, cut) + "…";
  }
  function attrOf(el, name) { return (el && el.getAttribute && el.getAttribute(name)) || ""; }
  function tagOf(el) { return String((el && el.nodeName) || "").toLowerCase(); }
  // within says whether node is anc or inside it.
  function within(node, anc) {
    for (var n = node; n; n = n.parentElement) if (n === anc) return true;
    return false;
  }
  // inChrome says whether head is in the app's header, menu or footer, and el is not.
  function inChrome(head, el) {
    for (var n = head.parentElement; n; n = n.parentElement) {
      if (/^(header|nav|aside|footer)$/.test(tagOf(n)) && !within(el, n)) return true;
    }
    return false;
  }
  function quoted(kind, name) { return name ? kind + ' "' + name + '"' : kind; }
  // fieldName is what a form field is called on the screen.
  function fieldName(el) {
    var label = el.labels && el.labels.length ? words(el.labels[0].textContent) : "";
    return label || words(attrOf(el, "aria-label")) || words(attrOf(el, "placeholder")) ||
      words(attrOf(el, "title")) || words(attrOf(el, "name"));
  }
  function inMenu(el) {
    for (var e = el, i = 0; e && i < 10; e = e.parentElement, i++) {
      var role = attrOf(e, "role");
      if (tagOf(e) === "nav" || tagOf(e) === "aside" || role === "navigation" || role === "menu" || role === "menubar") return true;
    }
    return false;
  }
  // whatIs says what el is, in Thai, by the words on it: ปุ่ม "บันทึก", ช่อง "สูง".
  function whatIs(el) {
    for (var e = el, i = 0; e && i < 6; e = e.parentElement, i++) {
      var t = tagOf(e), role = attrOf(e, "role");
      var name = words(attrOf(e, "aria-label")) || words(e.textContent) || words(attrOf(e, "title"));
      if (t === "input" || t === "select" || t === "textarea") {
        var type = e.type || attrOf(e, "type");
        if (/^(button|submit|reset)$/.test(type)) return quoted("ปุ่ม", words(e.value || attrOf(e, "value")) || fieldName(e));
        return quoted(/^(checkbox|radio)$/.test(type) ? "ตัวเลือก" : t === "select" ? "ช่องเลือก" : "ช่อง", fieldName(e));
      }
      if (t === "button" || role === "button" || t === "a" || role === "link" || role === "menuitem") {
        return quoted(inMenu(e) || role === "menuitem" ? "เมนู" : t === "a" || role === "link" ? "ลิงก์" : "ปุ่ม", name);
      }
      if (role === "tab") return quoted("แท็บ", name);
      if (t === "label") return quoted("ช่อง", name);
      if (/^h[1-6]$/.test(t) || role === "heading") return quoted("หัวข้อ", name);
      if (t === "th") return quoted("หัวตาราง", name);
      if (t === "td") return quoted("ช่องในตาราง", name);
      if (t === "img") return quoted("รูป", words(attrOf(e, "alt")));
    }
    var heading = el.querySelector && el.querySelector(HEADINGS);
    if (heading && words(heading.textContent)) return quoted("ส่วน", words(heading.textContent));
    var own = words(el.textContent, 60);
    if (own) return quoted("ข้อความ", own);
    var cls = attrOf(el, "class").trim().split(/\s+/)[0];
    return tagOf(el) + (el.id ? "#" + el.id : cls ? "." + cls : "");
  }
  // whereIs is the box and the window el is in, by their headings, leaving out the
  // screen's own heading: ใน "ขนาดกระจก" ในหน้าต่าง "แก้ไขรุ่นรถ".
  function whereIs(el, screen) {
    var box = "", win = "", boxDone = false;
    for (var e = el.parentElement, i = 0; e && i < 12 && tagOf(e) !== "body"; e = e.parentElement, i++) {
      var role = attrOf(e, "role");
      if (tagOf(e) === "dialog" || role === "dialog" || role === "alertdialog" || attrOf(e, "aria-modal") === "true") {
        var h = e.querySelector && e.querySelector(HEADINGS);
        win = words(attrOf(e, "aria-label")) || (h ? words(h.textContent) : "");
        win = win ? 'ในหน้าต่าง "' + win + '"' : "ในหน้าต่าง";
        break;
      }
      // The box is the nearest one with a heading, inside the screen's main part: the
      // first heading above it is the app's own header (NTC's "NTC Film Job").
      if (!box && !boxDone && i < 5 && e.querySelector) {
        var head = e.querySelector(HEADINGS);
        var name = head ? words(head.textContent) : "";
        if (name && name !== screen && !within(head, el) && !within(el, head) && !inChrome(head, el)) box = 'ใน "' + name + '"';
      }
      if (tagOf(e) === "main") boxDone = true;
    }
    if (box && win && win.indexOf(box.slice(3)) >= 0) box = "";
    return [box, win].filter(Boolean).join(" ");
  }
  // screenName is the screen the customer is on, as the app shows it: the menu marked
  // current, else the screen's main heading, else the tab's title.
  function screenName(doc) {
    var current = doc.querySelector('[aria-current="page"]');
    var heading = doc.querySelector("main h1") || doc.querySelector("h1");
    return words((current && words(current.textContent)) || (heading && words(heading.textContent)) || doc.title, 60);
  }
  function onScreen(screen) { return screen ? ' · หน้าจอ "' + words(screen, 60) + '"' : ""; }
  // pinLabel is a pinned element's label: ช่อง "สูง" ใน "ขนาดกระจก" · หน้าจอ "รุ่นรถ".
  function pinLabel(el, screen) {
    var where = whereIs(el, screen);
    return words(whatIs(el) + (where ? " " + where : "") + onScreen(screen), LABEL_MAX);
  }
  // regionWords is the text on the screen inside a crop, from items of { text, x, y,
  // w, h } in the crop's coordinates: each whose middle is inside, once, in order.
  function regionWords(items, box) {
    var seen = {}, out = [];
    items.forEach(function (it) {
      var cx = it.x + it.w / 2, cy = it.y + it.h / 2;
      var text = words(it.text, 200);
      if (!text || seen[text] || cx < box.x || cx > box.x + box.w || cy < box.y || cy > box.y + box.h) return;
      seen[text] = true;
      out.push(text);
    });
    return words(out.join(" "), 120);
  }
  // regionLabel is a crop's label: พื้นที่ 670×643 · หน้าจอ "รุ่นรถ" · ข้อความในกรอบ "…".
  function regionLabel(w, h, screen, inside) {
    return words("พื้นที่ " + Math.round(w) + "×" + Math.round(h) + onScreen(screen) +
      (inside ? ' · ข้อความในกรอบ "' + inside + '"' : ""), LABEL_MAX);
  }
  // noteWithScreen is the note of a report with nothing pinned on the page, with the
  // screen it was sent from when the note does not name it and there is room.
  function noteWithScreen(note, screen, pagePins) {
    if (!note || !screen || pagePins > 0 || note.indexOf(screen) >= 0) return note;
    var out = note + "\n(หน้าจอ: " + screen + ")";
    return out.length <= NOTE_MAX ? out : note;
  }
  // attachedLabel is the label of a picture the customer attached in the chat.
  function attachedLabel(name) {
    return words("รูปที่แนบ: " + name, LABEL_MAX);
  }
  // --- end of what the customer pointed at -----------------------------------------

  // textsOnScreen is every piece of text the page shows, with where it is on the
  // screen, for regionWords. The widget's own window is in a closed root, outside it.
  function textsOnScreen() {
    var out = [];
    try {
      var walk = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
      var range = document.createRange();
      for (var n = walk.nextNode(), i = 0; n && i < 5000; n = walk.nextNode(), i++) {
        if (!n.nodeValue || !n.nodeValue.trim()) continue;
        range.selectNodeContents(n);
        var r = range.getBoundingClientRect();
        if (r.width && r.height) out.push({ text: n.nodeValue, x: r.left, y: r.top, w: r.width, h: r.height });
      }
    } catch (e) { /* a page that will not be read: the crop keeps its size and screen */ }
    return out;
  }

  // Rasterize an already-loaded <img> to a (downscaled) data URI. An SVG loaded
  // as an <img> runs in restricted mode and cannot fetch external image URLs, so
  // a cloned <img src="https://…"> renders blank — the "placeholder div" look.
  // Painting the live element to a canvas embeds its actual pixels instead.
  // Returns null when the image isn't loaded yet or is a cross-origin canvas
  // taint (no client-side capture can read those — a browser security limit).
  function imgToDataURL(img) {
    try {
      var nw = img.naturalWidth,
        nh = img.naturalHeight;
      if (!img.complete || !nw || !nh) return null;
      var MAX = 1000; // hard cap on the longest side
      // Capture at the element's DISPLAYED size (never upscale), so a thumbnail
      // isn't stored at full natural resolution.
      var rect = img.getBoundingClientRect();
      var target = Math.min(MAX, Math.max(rect.width, rect.height) || Math.max(nw, nh));
      var scale = Math.min(1, target / Math.max(nw, nh));
      var cw = Math.max(1, Math.round(nw * scale));
      var ch = Math.max(1, Math.round(nh * scale));
      var c = document.createElement("canvas");
      c.width = cw;
      c.height = ch;
      c.getContext("2d").drawImage(img, 0, 0, cw, ch);
      return c.toDataURL("image/png"); // throws if the canvas is CORS-tainted
    } catch (e) {
      return null;
    }
  }

  function rectsIntersect(r, clip) {
    return r.right > clip.left && r.left < clip.right && r.bottom > clip.top && r.top < clip.bottom;
  }

  // Copy computed styles onto a clone tree so an SVG <foreignObject> renders it.
  // <img> elements are rasterized to data URIs (see imgToDataURL); an optional
  // clip rect (viewport coords) limits rasterization to images inside it, so a
  // small region crop doesn't embed every image on the page. background-image
  // URLs still won't load (that would need async fetching).
  function inlineStyles(src, dst, clip) {
    var cs = getComputedStyle(src);
    var s = "";
    for (var i = 0; i < cs.length; i++) {
      var p = cs[i];
      s += p + ":" + cs.getPropertyValue(p) + ";";
    }
    dst.setAttribute("style", s);
    if (
      src.tagName === "IMG" &&
      dst.tagName === "IMG" &&
      (!clip || rectsIntersect(src.getBoundingClientRect(), clip))
    ) {
      var uri = imgToDataURL(src);
      if (uri) {
        dst.setAttribute("src", uri);
        dst.removeAttribute("srcset"); // else the browser may re-pick the URL
      }
    }
    var sc = src.children || [];
    var dc = dst.children || [];
    for (var j = 0; j < sc.length && j < dc.length; j++) inlineStyles(sc[j], dc[j], clip);
  }

  // Fittcore takes PNG, JPEG or WebP only, so a snapshot (SVG, foreignObject) is
  // painted onto a canvas and sent as PNG, its longest side at most SHOT_MAX px.
  // Resolves "" when the browser will not paint it (a decode error or a tainted
  // canvas): the pin goes without a picture, never with the SVG.
  var SHOT_MAX = 1600;
  function svgToPNG(svgURI, w, h) {
    return new Promise(function (resolve) {
      if (!svgURI) return resolve("");
      var img = new Image();
      img.onload = function () {
        try {
          var scale = Math.min(1, SHOT_MAX / Math.max(w, h));
          var c = document.createElement("canvas");
          c.width = Math.max(1, Math.round(w * scale));
          c.height = Math.max(1, Math.round(h * scale));
          var ctx = c.getContext("2d");
          ctx.fillStyle = "#fff"; // a transparent page reads as black in most viewers
          ctx.fillRect(0, 0, c.width, c.height);
          ctx.drawImage(img, 0, 0, c.width, c.height);
          resolve(c.toDataURL("image/png"));
        } catch (e) {
          resolve("");
        }
      };
      img.onerror = function () { resolve(""); };
      img.src = svgURI;
    });
  }

  // Best-effort "screenshot" of one element, resolving to a PNG data URI (see
  // svgToPNG; cross-origin images/fonts may not render, which is acceptable). The
  // element is copied now; only the painting happens later.
  function captureElement(el) {
    try {
      var rect = el.getBoundingClientRect();
      var w = Math.max(1, Math.ceil(rect.width));
      var h = Math.max(1, Math.ceil(rect.height));
      var clone = el.cloneNode(true);
      inlineStyles(el, clone);
      clone.style.margin = "0";
      var html = new XMLSerializer().serializeToString(clone);
      var svg =
        "<svg xmlns='http://www.w3.org/2000/svg' width='" + w + "' height='" + h + "'>" +
        "<foreignObject width='100%' height='100%'>" +
        "<div xmlns='http://www.w3.org/1999/xhtml'>" + html + "</div>" +
        "</foreignObject></svg>";
      return svgToPNG("data:image/svg+xml;charset=utf-8," + encodeURIComponent(svg), w, h);
    } catch (e) {
      return Promise.resolve("");
    }
  }

  // addPin lists pin now and fills in its picture once shot is painted.
  function addPin(pin, shot) {
    pins.push(pin);
    shots.push(shot.then(function (png) {
      pin.region_shot = png;
      if (png && pins.indexOf(pin) >= 0) renderPins();
    }));
    renderPins();
  }

  function pageBox(el) {
    var r = el.getBoundingClientRect();
    return {
      x: Math.round(r.left + window.scrollX),
      y: Math.round(r.top + window.scrollY),
      w: Math.round(r.width),
      h: Math.round(r.height),
    };
  }

  // --- UI (Shadow DOM) --------------------------------------------------------

  // Closed, so the app's own browser tests cannot see these controls: CRN adds
  // the widget after the AI's tests pass, then reruns them, and Playwright
  // pierces open roots (a page-wide button count found 💬 too). People and
  // screen readers still see and use it. Keep using `root`: the host's shadowRoot is null.
  var host = document.createElement("div");
  host.id = "fitt-feedback-host";
  var root = host.attachShadow({ mode: "closed" });
  (document.body || document.documentElement).appendChild(host);

  // A page-level highlight box used during point mode (outside shadow so it can
  // sit over page content at page coordinates).
  var hl = document.createElement("div");
  hl.style.cssText =
    "position:fixed;z-index:2147483646;pointer-events:none;border:2px solid " +
    GREEN + ";background:rgba(88,204,2,0.12);border-radius:4px;display:none;";
  document.documentElement.appendChild(hl);

  root.innerHTML =
    "<style>" +
    ":host{all:initial}" +
    "*{box-sizing:border-box;font-family:ui-sans-serif,system-ui,-apple-system,'Segoe UI',sans-serif}" +
    ".fab{position:fixed;right:20px;bottom:20px;z-index:2147483647;width:56px;height:56px;border-radius:50%;" +
    "background:" + GREEN + ";color:#fff;border:none;box-shadow:0 4px 0 #61b800,0 8px 24px rgba(0,0,0,.25);" +
    "font-size:24px;cursor:pointer;transition:transform .1s}" +
    ".fab:active{transform:translateY(4px);box-shadow:0 0 0 #61b800,0 4px 16px rgba(0,0,0,.25)}" +
    ".panel{position:fixed;right:20px;bottom:88px;z-index:2147483647;width:340px;max-width:calc(100vw - 40px);" +
    "max-height:calc(100vh - 120px);overflow:auto;background:#fff;color:#3c3c3c;border:2px solid #e5e5e5;" +
    "border-radius:16px;box-shadow:0 16px 48px rgba(0,0,0,.28);padding:16px}" +
    ".panel[hidden]{display:none}" +
    "h3{margin:0 0 10px;font-size:15px;font-weight:800;color:#3c3c3c}" +
    ".row{display:flex;gap:6px;flex-wrap:wrap;margin-bottom:10px}" +
    ".chip{flex:1;min-width:60px;padding:7px 4px;border:2px solid #e5e5e5;border-radius:10px;background:#fff;" +
    "font-size:12px;font-weight:800;cursor:pointer;color:#777;text-align:center}" +
    ".chip.on{border-color:" + GREEN + ";color:" + GREEN + ";background:rgba(88,204,2,.08)}" +
    ".chip.on.prio{border-color:#1cb0f6;color:#1cb0f6;background:rgba(28,176,246,.08)}" +
    "label{font-size:11px;text-transform:uppercase;letter-spacing:.05em;color:#afafaf;font-weight:800;display:block;margin:2px 0 6px}" +
    "textarea{width:100%;min-height:64px;border:2px solid #e5e5e5;border-radius:10px;padding:8px;font-size:13px;" +
    "resize:vertical;font-family:inherit;color:#3c3c3c}" +
    "textarea:focus,input:focus{outline:none;border-color:" + GREEN + "}" +
    ".pinbtn{width:100%;padding:9px;border:2px dashed #cfcfcf;border-radius:10px;background:#fafafa;color:#777;" +
    "font-size:13px;font-weight:800;cursor:pointer;margin-bottom:10px}" +
    ".pinbtn.on{border-color:" + GREEN + ";color:" + GREEN + ";border-style:solid;background:rgba(88,204,2,.06)}" +
    ".cropbtn{width:100%;padding:9px;border:2px dashed #cfcfcf;border-radius:10px;background:#fafafa;color:#777;" +
    "font-size:13px;font-weight:800;cursor:pointer;margin-bottom:10px}" +
    ".cropbtn.on{border-color:" + GREEN + ";color:" + GREEN + ";border-style:solid;background:rgba(88,204,2,.06)}" +
    ".pins{list-style:none;margin:0 0 10px;padding:0;display:flex;flex-direction:column;gap:6px}" +
    ".pin{display:flex;gap:8px;align-items:flex-start;border:1px solid #eee;border-radius:8px;padding:6px}" +
    ".pin img{width:64px;height:auto;max-height:48px;border-radius:4px;border:1px solid #eee;object-fit:cover;cursor:zoom-in}" +
    // A pin's picture full size, over everything; a click anywhere or Esc closes it.
    ".zoom{position:fixed;inset:0;z-index:2147483647;background:rgba(0,0,0,.8);display:flex;align-items:center;" +
    "justify-content:center;padding:24px;cursor:zoom-out}" +
    ".zoom[hidden]{display:none}" +
    ".zoom img{max-width:100%;max-height:100%;border-radius:8px;background:#fff;box-shadow:0 16px 48px rgba(0,0,0,.5)}" +
    ".pin .pb{flex:1;min-width:0}" +
    ".pin code{font-size:10px;color:" + GREEN + ";display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}" +
    ".pin input{width:100%;border:1px solid #e5e5e5;border-radius:6px;padding:4px 6px;font-size:12px;margin-top:3px}" +
    ".pin .x{border:none;background:none;color:#ff4b4b;cursor:pointer;font-size:14px;font-weight:800;padding:0 2px}" +
    ".send{width:100%;padding:11px;border:none;border-radius:12px;background:" + GREEN + ";color:#fff;" +
    "font-size:14px;font-weight:800;cursor:pointer;box-shadow:0 4px 0 #61b800}" +
    ".send:active{transform:translateY(4px);box-shadow:0 0 0 #61b800}" +
    ".send:disabled{opacity:.6;cursor:default}" +
    ".status{font-size:12px;text-align:center;margin-top:8px;color:#777;min-height:16px}" +
    ".status.ok{color:" + GREEN + "}.status.err{color:#ff4b4b}" +
    // 💬 assistant chat and 🎤 (23 Nov 2026).
    ".chat[hidden],.fhead[hidden],.ftail[hidden],.mic[hidden],.back[hidden]{display:none}" +
    ".log{display:flex;flex-direction:column;gap:6px;max-height:240px;overflow:auto;margin-bottom:8px;padding-right:8px}" +
    ".msg{padding:7px 10px;border-radius:12px;font-size:13px;line-height:1.5;max-width:88%;white-space:pre-wrap;overflow-wrap:anywhere}" +
    ".msg.me{background:#e8f4ff;align-self:flex-end}.msg.bot{background:#f2f2f2;align-self:flex-start}" +
    ".msg.note{background:none;color:#999;font-size:12px;align-self:center;text-align:center}" +
    ".ask{display:flex;gap:6px;align-items:center;margin-bottom:6px}" +
    ".askin{flex:1;min-width:0;border:2px solid #e5e5e5;border-radius:10px;padding:8px;font-size:13px;font-family:inherit;color:#3c3c3c}" +
    ".askgo,.mic{flex:none;width:34px;height:34px;border-radius:50%;border:none;cursor:pointer;font-size:15px;display:grid;place-items:center}" +
    ".askgo{background:" + GREEN + ";color:#fff}.askgo:disabled{opacity:.5;cursor:default}" +
    ".mic{background:#f2f2f2}.mic.on{background:#ff4b4b;color:#fff;animation:fittpulse 1s infinite}.mic.off{opacity:.45}" +
    "@keyframes fittpulse{50%{box-shadow:0 0 0 6px rgba(255,75,75,.2)}}" +
    ".atts{display:flex;flex-wrap:wrap;gap:6px;margin-bottom:6px}.atts:empty{display:none}" +
    ".att{display:flex;align-items:center;gap:4px;max-width:100%;border:1px solid #e5e5e5;border-radius:999px;padding:2px 4px 2px 8px;font-size:11px;color:#555}" +
    ".att span{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;max-width:150px}" +
    ".att img{width:20px;height:20px;object-fit:cover;border-radius:4px}" +
    ".att button{border:none;background:none;color:#ff4b4b;cursor:pointer;font-weight:800;padding:0 4px}" +
    ".clip{flex:none;width:34px;height:34px;border-radius:50%;border:none;cursor:pointer;font-size:15px;display:grid;place-items:center;background:#f2f2f2}" +
    ".self{display:block;margin:0 0 10px auto;border:none;background:none;padding:0;color:#0b7fb5;font-weight:700;cursor:pointer;font-size:12px;text-decoration:underline}" +
    ".back{display:block;margin:0 0 10px;border:none;background:none;padding:0;color:#0b7fb5;font-weight:700;cursor:pointer;font-size:12px;text-decoration:underline}" +
    ".notewrap{position:relative}.notewrap textarea{padding-right:42px}.notewrap .mic{position:absolute;right:6px;bottom:10px}" +
    // 🐞 error surface — a second FAB that only appears when errors are detected.
    ".efab{position:fixed;right:84px;bottom:20px;z-index:2147483647;width:56px;height:56px;border-radius:50%;" +
    "background:#ff4b4b;color:#fff;border:none;box-shadow:0 4px 0 #c93b3b,0 8px 24px rgba(0,0,0,.25);" +
    "font-size:24px;cursor:pointer;transition:transform .1s}" +
    ".efab:active{transform:translateY(4px);box-shadow:0 0 0 #c93b3b,0 4px 16px rgba(0,0,0,.25)}" +
    ".efab[hidden]{display:none}" +
    ".ebadge{position:absolute;top:-4px;right:-4px;min-width:20px;height:20px;padding:0 4px;border-radius:10px;" +
    "background:#fff;color:#ff4b4b;font-size:12px;font-weight:800;line-height:18px;border:2px solid #ff4b4b}" +
    ".elist{list-style:none;margin:0 0 10px;padding:0;display:flex;flex-direction:column;gap:6px}" +
    ".eitem{border:1px solid #ffdada;border-radius:8px;padding:8px;background:#fff6f6;text-align:left}" +
    ".emsg{font-size:12px;color:#c92a2a;font-weight:700;word-break:break-word}" +
    ".esrc{font-size:10px;color:#999;margin-top:3px;word-break:break-all}" +
    ".esend{background:#ff4b4b;box-shadow:0 4px 0 #c93b3b}.esend:active{box-shadow:0 0 0 #c93b3b}" +
    // 📋 ticket window: a button left of 💬 (🐞 moves one further left) and a modal.
    ".efab.shift{right:148px}" +
    ".tfab{position:fixed;right:84px;bottom:20px;z-index:2147483647;width:56px;height:56px;border-radius:50%;" +
    "background:#fff;border:2px solid #e5e5e5;box-shadow:0 4px 0 #d4d4d4,0 8px 24px rgba(0,0,0,.2);font-size:24px;cursor:pointer;transition:transform .1s}" +
    ".tfab:active{transform:translateY(4px);box-shadow:0 0 0 #d4d4d4,0 4px 16px rgba(0,0,0,.2)}" +
    ".tfab[hidden],.tbadge[hidden],.tscrim[hidden],.tfoot[hidden]{display:none}" +
    ".tbadge{position:absolute;top:-6px;right:-6px;min-width:22px;height:22px;padding:0 5px;border-radius:11px;background:#ff4b4b;" +
    "color:#fff;font-size:12px;font-weight:800;line-height:18px;border:2px solid #fff}" +
    ".tscrim{position:fixed;inset:0;z-index:2147483647;background:rgba(20,24,16,.42);display:flex;align-items:center;justify-content:center;padding:20px}" +
    ".tmodal{width:min(720px,100%);height:min(620px,100%);background:#fff;color:#3c3c3c;border-radius:18px;border:2px solid #e5e5e5;" +
    "box-shadow:0 24px 64px rgba(0,0,0,.35);display:flex;flex-direction:column;overflow:hidden}" +
    ".ttop{display:flex;justify-content:space-between;align-items:flex-start;gap:12px;padding:16px 18px 10px}" +
    ".ttop h3{margin:0 0 2px;font-size:17px}" +
    ".tsrc{margin:0;font-size:12px;color:#6f6f6f;line-height:1.5}.tsrc b{color:#3c3c3c}" +
    ".tclose{border:none;background:#f3f3f3;width:32px;height:32px;border-radius:50%;cursor:pointer;font-size:14px;color:#6f6f6f;flex:none}" +
    ".ttabs{display:flex;gap:6px;padding:0 18px 12px;border-bottom:2px solid #f0f0f0;overflow-x:auto;flex:none}" +
    ".ttab{padding:7px 12px;border:2px solid #e5e5e5;border-radius:10px;background:#fff;font-size:13px;font-weight:800;color:#6f6f6f;cursor:pointer;white-space:nowrap}" +
    ".ttab.on{border-color:" + GREEN + ";color:#2f7a00;background:rgba(88,204,2,.08)}.ttab:disabled{opacity:.5;cursor:default}" +
    ".tn{display:inline-block;min-width:20px;padding:0 6px;border-radius:999px;background:#ededed;font-size:11px;margin-left:4px;text-align:center}" +
    ".tn:empty{display:none}.ttab.on .tn{background:" + GREEN + ";color:#fff}" +
    ".tfind{flex:none;padding:10px 18px 0}.tfind[hidden]{display:none}" +
    ".tq{width:100%;box-sizing:border-box;padding:9px 12px;border:2px solid #e5e5e5;border-radius:10px;font-size:13px;font-family:inherit;background:#fff;color:#3c3c3c}" +
    ".tq:focus{outline:none;border-color:" + GREEN + "}.tfound{margin:0 0 8px;font-size:12px;color:#6f6f6f}" +
    ".tbody{flex:1;min-height:0;overflow:auto;padding:12px 18px}" +
    ".tfoot{flex:none;display:flex;align-items:center;justify-content:space-between;gap:12px;padding:12px 18px 16px;border-top:2px solid #f0f0f0}" +
    ".send.tgo{width:auto;padding:11px 18px}.tinfo{font-size:13px;color:#6f6f6f}" +
    ".tghost{padding:10px 14px;border:2px solid #e5e5e5;border-radius:12px;background:#fff;font-weight:800;color:#6f6f6f;cursor:pointer;font-size:13px}" +
    ".tlink{border:none;background:none;padding:0;color:#0b7fb5;font-weight:700;cursor:pointer;font-size:inherit;text-decoration:underline}" +
    ".tlisthead{display:flex;justify-content:space-between;align-items:center;gap:10px;flex-wrap:wrap;font-size:12px;color:#6f6f6f;margin-bottom:8px}" +
    // The panel's label style (small grey capitals) is for its field names, not these.
    ".tmodal label{text-transform:none;letter-spacing:normal;font-size:inherit;font-weight:400;color:inherit;margin:0}" +
    ".tmodal .tselall{display:flex;align-items:center;gap:8px;font-weight:700;color:#3c3c3c;cursor:pointer;padding-left:10px}" +
    ".tlist{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:8px}" +
    ".tk{border:2px solid #e5e5e5;border-radius:12px;padding:10px}.tk.on{border-color:" + GREEN + ";background:rgba(88,204,2,.05)}" +
    ".tpick{display:grid;grid-template-columns:26px minmax(0,1fr);gap:4px;cursor:pointer}" +
    ".tmodal input[type=checkbox]{width:18px;height:18px;accent-color:" + GREEN + ";margin:2px 0 0}" +
    ".tmain{min-width:0;display:flex;flex-direction:column;gap:6px}" +
    ".tmeta{display:flex;flex-wrap:wrap;gap:6px;align-items:center;font-size:11px;color:#6f6f6f}" +
    ".ttag{font-weight:800;padding:2px 8px;border-radius:999px;background:#f3f3f3;color:#555}" +
    ".ttag.high{background:#ffecec;color:#c92a2a}.ttag.med{background:#e8f6fe;color:#0b7fb5}" +
    ".tpath{font-family:ui-monospace,Menlo,monospace;font-size:11px;color:#2f7a00}" +
    ".ttxt{font-size:13px;line-height:1.55;overflow-wrap:anywhere}.tpins{font-size:11px;color:#6f6f6f}" +
    ".tby{display:block;margin-top:4px;font-size:11px;color:#6f6f6f;overflow-wrap:anywhere}" +
    ".tk.ro{background:#fafafa}.tro{display:block;margin-top:4px;font-size:11px;color:#8a5a00;overflow-wrap:anywhere}" +
    ".tempty{text-align:center;padding:40px 12px;color:#6f6f6f;font-size:13px;line-height:1.6}" +
    ".tempty b{display:block;color:#3c3c3c;font-size:15px;margin-bottom:4px}.terr{color:#c92a2a}" +
    ".tflash{margin:0 0 12px;padding:10px 12px;border-radius:10px;background:rgba(88,204,2,.12);color:#2f7a00;font-weight:700;font-size:13px}" +
    ".tlogin{text-align:center;padding:36px 12px;display:flex;flex-direction:column;align-items:center;gap:12px;font-size:13px;line-height:1.6;color:#6f6f6f}" +
    ".tlogin b{color:#3c3c3c;font-size:16px}.tlogin p{margin:0;max-width:44ch}" +
    ".tconfirm h4{margin:4px 0 6px;font-size:16px}.tconfirm p{margin:0 0 12px;font-size:13px;color:#6f6f6f}" +
    ".tpre{margin:0;padding:10px 12px;border-radius:10px;background:#f7f8f5;border:1px solid #e5e5e5;font-family:ui-monospace,Menlo,monospace;" +
    "font-size:12px;line-height:1.6;white-space:pre-wrap;overflow-wrap:anywhere}" +
    ".tsum{display:flex;flex-wrap:wrap;gap:6px;margin-bottom:12px}" +
    ".tbatch{margin-bottom:16px}.tbatch h5{font-size:12px;font-weight:800;color:#a3a3a3;margin:0 0 4px}" +
    ".trow{width:100%;display:grid;grid-template-columns:minmax(0,1fr) auto;gap:10px;align-items:center;text-align:left;border:none;" +
    "background:none;border-bottom:1px solid #e3e3e3;padding:12px 4px;cursor:pointer;color:inherit}" +
    ".ttitle{font-size:13px;line-height:1.45;min-width:0;overflow-wrap:anywhere}.ttitle small{display:block;color:#6f6f6f;font-size:11px;margin-top:2px}" +
    ".ttitle small.thint{color:#3c3c3c;font-size:12px;margin-top:4px}" +
    ".tpill{font-size:11px;font-weight:800;padding:3px 9px;border-radius:999px;white-space:nowrap}" +
    ".tpill.wait{background:#efefef;color:#5f5f5f}.tpill.doing{background:#fff4e5;color:#b25e00}.tpill.check{background:#e8f6fe;color:#0b7fb5}" +
    ".tpill.done{background:rgba(88,204,2,.15);color:#2f7a00}.tpill.wont{background:#f3f3f3;color:#8a8a8a}.tpill.bad{background:#ffecec;color:#c92a2a}" +
    ".tcode{font-family:ui-monospace,Menlo,monospace;font-size:28px;font-weight:800;letter-spacing:.12em;color:#3c3c3c;" +
    "padding:8px 16px;border:2px dashed #cfcfcf;border-radius:12px;background:#fafafa}" +
    "a.send{display:inline-block;text-decoration:none;text-align:center}" +
    ".tunder:empty{display:none}.tunder{padding:6px 0 0 30px}" +
    ".timgs{display:flex;flex-wrap:wrap;gap:6px;margin-top:6px}" +
    ".timgs img{width:72px;height:54px;object-fit:cover;border-radius:6px;border:1px solid #e5e5e5;cursor:zoom-in;background:#f3f3f3}" +
    ".tmore{text-align:center;margin:12px 0 0}" +
    ".tdetail{padding:8px 4px 14px;font-size:13px;line-height:1.6;border-bottom:1px solid #f0f0f0}.tdetail p{margin:0 0 8px}" +
    ".treply{background:#f5f8f2;border-radius:8px;padding:8px 10px}" +
    ".ttl{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:18px}" +
    ".tver{display:grid;grid-template-columns:52px minmax(0,1fr);gap:12px}.tver+.tver{border-top:2px solid #f0f0f0;padding-top:16px}" +
    ".tvtag{font-weight:800;font-size:15px;color:#fff;background:" + GREEN + ";border-radius:10px;height:32px;display:flex;align-items:center;" +
    "justify-content:center;box-shadow:0 3px 0 #61b800}.tvtag.old{background:#c4cbbc;box-shadow:0 3px 0 #a7ae9f}" +
    ".tver h4{margin:5px 0 8px;font-size:14px;display:flex;flex-wrap:wrap;gap:6px;align-items:center}.tver h4 small{font-weight:500;color:#6f6f6f;font-size:12px}" +
    "@media (max-width:520px){.tscrim{padding:8px}.tmodal{height:100%}.ttop,.tbody,.ttabs,.tfind{padding-left:12px;padding-right:12px}.ttabs{flex-wrap:wrap}.tver{grid-template-columns:40px minmax(0,1fr);gap:8px}.tvtag{font-size:13px}}" +
    "</style>" +
    "<button class='fab' title='Send feedback'>💬</button>" +
    "<div class='panel' hidden>" +
    "<h3>💬 บอกสิ่งที่อยากให้แก้</h3>" +
    "<div class='chat' hidden><div class='log' aria-live='polite'></div><div class='atts'></div>" +
    "<div class='ask'><button class='clip' title='แนบรูปหรือเอกสาร' aria-label='แนบรูปหรือเอกสาร'>📎</button>" +
    "<input class='filein' type='file' multiple hidden accept='image/png,image/jpeg,image/webp,application/pdf,text/plain,text/csv,.pdf,.txt,.csv,.xlsx,.docx,application/vnd.openxmlformats-officedocument.spreadsheetml.sheet,application/vnd.openxmlformats-officedocument.wordprocessingml.document'>" +
    "<input class='askin' maxlength='2000' placeholder='พิมพ์ กด 🎤 พูด หรือวางรูปที่แคปไว้'>" +
    "<button class='mic askmic' hidden title='พูดแทนพิมพ์' aria-label='พูดแทนพิมพ์'>🎤</button>" +
    "<button class='askgo' title='ส่งข้อความ' aria-label='ส่งข้อความ'>➤</button></div>" +
    "<button class='self'>เขียนคำขอเอง</button></div>" +
    "<button class='back' hidden>← กลับไปคุยกับ AI</button>" +
    "<div class='fhead'><label>ประเภท</label><div class='row cat'>" +
    "<button class='chip' data-cat='bug'>🐞 bug</button>" +
    "<button class='chip on' data-cat='feature'>✨ feature</button>" +
    "<button class='chip' data-cat='style'>🎨 style</button></div>" +
    "<label>ความสำคัญ</label><div class='row prio'>" +
    "<button class='chip prio' data-prio='low'>low</button>" +
    "<button class='chip prio on' data-prio='med'>med</button>" +
    "<button class='chip prio' data-prio='high'>high</button></div></div>" +
    "<button class='pinbtn'>📍 ปักจุดบนหน้า</button>" +
    "<button class='cropbtn'>◻ ลากครอปพื้นที่</button>" +
    "<ul class='pins'></ul>" +
    "<div class='ftail'><label class='notelbl'>สิ่งที่อยากให้แก้</label>" +
    "<div class='notewrap'><textarea placeholder='เช่น ย้ายปุ่มบันทึกไปไว้ใต้ตาราง (บอกด้วยว่าหน้าไหน หรือกด 📍 ชี้จุด)'></textarea>" +
    "<button class='mic notemic' hidden title='พูดแทนพิมพ์' aria-label='พูดแทนพิมพ์'>🎤</button></div>" +
    "<button class='send'>ส่ง feedback</button></div>" +
    "<div class='status'></div>" +
    "</div>" +
    "<button class='efab' hidden title='ตรวจพบ error — ส่งไปแก้'>🐞<span class='ebadge'>0</span></button>" +
    "<div class='panel epanel' hidden>" +
    "<h3>🐞 ตรวจพบ error ในระบบ</h3>" +
    "<ul class='elist'></ul>" +
    "<button class='send esend'>🛠 ส่งไปแก้</button>" +
    "<div class='status estatus'></div>" +
    "</div>" +
    "<button class='tfab' hidden title='ticket ของฉัน' aria-label='ticket ของฉัน'>📋<span class='tbadge' hidden>0</span></button>" +
    "<div class='tscrim' hidden><div class='tmodal' role='dialog' aria-modal='true' aria-label='ticket ของฉัน'>" +
    "<div class='ttop'><div><h3>📋 ticket ของฉัน</h3><p class='tsrc'></p></div><button class='tclose' aria-label='ปิด'>✕</button></div>" +
    "<div class='ttabs' role='tablist'><button class='ttab on' role='tab' data-tab='new'>รอส่ง<span class='tn tn-new'></span></button>" +
    "<button class='ttab' role='tab' data-tab='sent'>ส่งแล้ว<span class='tn tn-sent'></span></button>" +
    "<button class='ttab' role='tab' data-tab='doing'>อยู่ระหว่างดำเนินการ<span class='tn tn-doing'></span></button>" +
    "<button class='ttab' role='tab' data-tab='done'>แก้ไขแล้ว<span class='tn tn-done'></span></button></div>" +
    "<div class='tfind' hidden><input type='search' class='tq' maxlength='100' placeholder='ค้นหาข้อความ หน้า ผู้ส่ง หรือ build' aria-label='ค้นหาในรายการ'></div>" +
    "<div class='tbody'></div><div class='tfoot' hidden></div></div></div>" +
    "<div class='zoom' hidden title='คลิกเพื่อปิด'><img alt=''></div>";

  var fab = root.querySelector(".fab");
  var panel = root.querySelector(".panel");
  var pinbtn = root.querySelector(".pinbtn");
  var cropbtn = root.querySelector(".cropbtn");
  var pinsEl = root.querySelector(".pins");
  var noteEl = root.querySelector("textarea");
  var sendBtn = root.querySelector(".send");
  if (TICKETS) sendBtn.textContent = "บันทึก ticket";
  var statusEl = root.querySelector(".status");
  var zoom = root.querySelector(".zoom");
  var zoomImg = zoom.querySelector("img");

  function openZoom(src) {
    zoomImg.src = src;
    zoom.hidden = false;
  }
  function closeZoom() {
    zoom.hidden = true;
    zoomImg.removeAttribute("src");
  }
  zoom.addEventListener("click", closeZoom);
  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape" && !zoom.hidden) closeZoom();
  });

  // --- 🐞 error capture (auto-detect) -----------------------------------------
  // A second FAB that only appears once an error is caught. Same confirm-to-send
  // model: it opens a panel listing the (deduped) errors; the operator reviews and
  // clicks "ส่งไปแก้" to POST them as category:"error" feedback (→ edit build).
  var efab = root.querySelector(".efab");
  var ebadge = root.querySelector(".ebadge");
  var epanel = root.querySelector(".epanel");
  var elistEl = root.querySelector(".elist");
  var esendBtn = root.querySelector(".esend");
  var estatusEl = root.querySelector(".estatus");
  var errors = [];

  function esc(s) {
    return String(s).replace(/[&<>]/g, function (c) { return c === "&" ? "&amp;" : c === "<" ? "&lt;" : "&gt;"; });
  }

  function captureError(source, message, stack, request) {
    message = String(message || "").trim();
    if (!message || message === "Script error.") return; // cross-origin noise
    var first = (stack || "").split("\n")[0] || "";
    var key = source + "|" + message + "|" + first;
    for (var i = 0; i < errors.length; i++) {
      if (errors[i].key === key) { errors[i].count++; renderErrors(); return; } // dedup
    }
    if (errors.length >= 50) return; // cap runaway loops
    errors.push({
      key: key, source: source, message: message.slice(0, 500),
      stack: String(stack || "").slice(0, 4000), request: request || null, count: 1,
    });
    renderErrors();
  }

  function renderErrors() {
    esendBtn.disabled = false;
    var n = errors.length;
    efab.hidden = n === 0;
    ebadge.textContent = String(n);
    if (n === 0) epanel.hidden = true;
    elistEl.innerHTML = errors.map(function (er) {
      var req = er.request ? " · " + er.request.status + " " + esc(er.request.url) : "";
      return "<li class='eitem'><div class='emsg'>" + esc(er.message) +
        (er.count > 1 ? " ×" + er.count : "") + "</div><div class='esrc'>" + esc(er.source) + req + "</div></li>";
    }).join("");
    esendBtn.textContent = "🛠 ส่งไปแก้ (" + n + ")";
  }

  efab.addEventListener("click", function () {
    panel.hidden = true; // don't overlap the feedback panel
    epanel.hidden = !epanel.hidden;
  });

  function esetStatus(msg, kind) {
    estatusEl.textContent = msg;
    estatusEl.className = "status estatus" + (kind ? " " + kind : "");
  }

  esendBtn.addEventListener("click", function () {
    if (!errors.length) return;
    esendBtn.disabled = true;
    esetStatus("กำลังส่ง…", "");
    var batch = errors.slice();
    Promise.all(batch.map(function (er) {
      return fetch(INGEST, {
        method: "POST",
        headers: jsonHeaders(INGEST),
        body: JSON.stringify({
          project_id: PROJECT, category: "error", priority: "high",
          note: er.message, page_url: location.href, reporter: "",
          payload: {
            error: { message: er.message, stack: er.stack, source: er.source, request: er.request, count: er.count },
            viewport: { w: window.innerWidth, h: window.innerHeight }, user_agent: navigator.userAgent,
          },
        }),
      }).then(function (res) { if (!res.ok) throw new Error("HTTP " + res.status); });
    })).then(function () {
      esetStatus("ส่งไปแก้แล้ว ✓", "ok");
      errors = []; renderErrors();
      setTimeout(function () { epanel.hidden = true; esetStatus("", ""); }, 1500);
    }).catch(function (e) {
      esetStatus("ส่งไม่สำเร็จ — " + e.message, "err");
      esendBtn.disabled = false;
    });
  });

  // Global hooks + a bridge the app's React error boundary can call:
  //   window.__fittReportError(message, stack)  → shows up as a 🐞 error.
  window.addEventListener("error", function (e) {
    captureError("onerror", (e && e.message) || (e && e.error && e.error.message) || "Uncaught error",
      (e && e.error && e.error.stack) || (e && e.filename ? e.filename + ":" + e.lineno + ":" + e.colno : ""));
  });
  window.addEventListener("unhandledrejection", function (e) {
    var r = e && e.reason;
    captureError("unhandledrejection", (r && r.message) || String(r || "Unhandled rejection"), (r && r.stack) || "");
  });
  window.__fittReportError = function (message, stack, source) { captureError(source || "boundary", message, stack); };
  if (window.fetch) {
    var _fetch = window.fetch;
    window.fetch = function (input, init) {
      var url = typeof input === "string" ? input : (input && input.url) || "";
      var method = (init && init.method) || (input && input.method) || "GET";
      return _fetch.apply(this, arguments).then(function (res) {
        // 5xx = server error (a real bug). Skip our own ingest POSTs to avoid loops.
        if (res && res.status >= 500 && url.indexOf(INGEST) === -1 && (!TICKETS || url.indexOf(TICKETS) === -1)) {
          captureError("fetch", "HTTP " + res.status + " — " + method + " " + url, "",
            { url: url, method: method, status: res.status });
        }
        return res;
      });
    };
  }

  // --- 📋 ticket window -------------------------------------------------------
  // With data-tickets the signed-in app user sees the app's tickets in their
  // company's own fittcore and sends the ones they pick out of the company to DV.
  // Every call goes through the app's route, which holds the user's fittcore token
  // on the server (DV's contract, part A rev1.2): this page never sees it. Status
  // text and reasons are fittcore's own words, shown as they come; under each status a
  // plain line of CRN's says what it means (THINT, DV 30 Nov 2026).
  var tfab = root.querySelector(".tfab");
  var tbadge = root.querySelector(".tbadge");
  var tscrim = root.querySelector(".tscrim");
  var tsrc = root.querySelector(".tsrc");
  var tbody = root.querySelector(".tbody");
  var tfoot = root.querySelector(".tfoot");
  var tclose = root.querySelector(".tclose");
  var ttabs = root.querySelectorAll(".ttab");
  var tmodal = root.querySelector(".tmodal");
  var thead = root.querySelector(".ttop h3");
  var tfind = root.querySelector(".tfind");
  var tq = root.querySelector(".tq");
  var TCAT = { bug: "🐞 bug", feature: "✨ feature", style: "🎨 style", error: "⚠️ error" };
  // Only the pill's colour comes from the status code; its words are status_label.
  var TPILL = { pending_send: "wait", withheld: "wont", sending: "doing", send_delayed: "doing", send_failed: "bad",
    received: "wait", in_progress: "doing", in_review: "check", fixed: "done", on_uat: "done", closed: "wont" };
  // What each status means, in a plain line under fittcore's own status_label, which is
  // shown as it comes: OKR's users could not tell what the labels meant (DV, 30 Nov 2026).
  // It goes by the status code alone; a code it does not know gets no line.
  var THINT = { withheld: "ผู้ดูแลของบริษัทตัดสินว่าไม่ส่งเรื่องนี้ต่อ", sending: "กำลังส่งให้ทีม DV",
    send_delayed: "ส่งออกไปนานกว่า 1 ชั่วโมงแล้ว แต่ยังไม่ถึงทีม DV", send_failed: "ส่งให้ทีม DV ไม่สำเร็จ",
    received: "ทีม DV ได้รับเรื่องแล้ว รอเริ่มแก้", in_progress: "ทีม DV กำลังแก้เรื่องนี้",
    in_review: "แก้เสร็จแล้ว อยู่ระหว่างตรวจก่อนออกรุ่นใหม่", fixed: "แก้เสร็จแล้ว ออกรุ่นใหม่แล้ว รอขึ้นเครื่องทดสอบ (UAT)",
    on_uat: "ขึ้นเครื่องทดสอบ (UAT) แล้ว ลองใช้ได้เลย", closed: "ทีม DV จะไม่แก้เรื่องนี้" };
  // How long a challenge the fittcore approves by itself may take to bring its token.
  var AUTO_WAIT_MS = 30000;
  var tk = { view: "", tab: "new", items: [], source: null, cursor: null, loading: false, error: "", flash: "",
    sel: {}, open: {}, images: {}, confirm: null, busy: false, pending: null, note: "", name: "", polling: 0, mine: false,
    q: "", again: false, autoSince: 0 };

  // ticketCall calls one op of the app's route; it answers { status, data } and
  // status 0 when the network failed.
  function ticketCall(method, op, params, body) {
    var url = TICKETS + (TICKETS.indexOf("?") >= 0 ? "&" : "?") + "op=" + op;
    for (var k in params) if (params[k] != null && params[k] !== "") url += "&" + k + "=" + encodeURIComponent(params[k]);
    var init = { method: method, credentials: "same-origin", headers: own(TICKETS) ? { "X-Fitt-Feedback": "1" } : {} };
    if (body) { init.headers = jsonHeaders(TICKETS); init.body = JSON.stringify(body); }
    return fetch(url, init).then(function (res) {
      return res.text().then(function (text) {
        var data = null;
        try { data = text ? JSON.parse(text) : null; } catch (e) { data = null; }
        return { status: res.status, data: data || {} };
      });
    }, function () { return { status: 0, data: {} }; });
  }
  function ticketURL(op, params) {
    var url = TICKETS + (TICKETS.indexOf("?") >= 0 ? "&" : "?") + "op=" + op;
    for (var k in params) url += "&" + k + "=" + encodeURIComponent(params[k]);
    return url;
  }
  function escq(s) { return esc(s).replace(/"/g, "&quot;").replace(/'/g, "&#39;"); }
  function said(r, fallback) { return (r.data && r.data.message) || fallback; }

  // follow handles the answers every op may give: the site does not offer the
  // window, or the app user is not signed in.
  function follow(r) {
    if (r.status === 503 && r.data.error === "not_open") { show("closed"); return true; }
    if (r.status === 401 && r.data.error === "app_login") { show("applogin"); return true; }
    return false;
  }
  function show(view, note) {
    tk.view = view;
    tk.note = note || "";
    if (view !== "pending" && view !== "connecting") tk.pending = null;
    if (view !== "connecting") tk.autoSince = 0;
    renderTickets();
  }

  // enter: the route holds the user's token; the list comes next.
  function enter(name) {
    tk.name = name || "";
    tk.view = "ready";
    loadTickets(true);
  }

  // approving waits for a challenge's token. One the fittcore approves by itself shows
  // only "กำลังเชื่อมต่อ fittcore…"; any other shows its code and approval link, as ever.
  function approving(p) {
    tk.pending = p;
    if (p.auto && !tk.autoSince) tk.autoSince = Date.now();
    show(p.auto ? "connecting" : "pending");
    poll();
  }

  // answered handles the route's answer to a login, pressed or the widget's own.
  function answered(r, note) {
    tk.busy = false;
    if (follow(r)) return;
    if (r.status === 200 && r.data.ready) return enter(r.data.name);
    if (r.status === 200 && r.data.pending) return approving(r.data.pending);
    if (r.status === 200 && r.data.manual) return show("login", note);
    // The company fittcore does not take this user as the company's (DV, 30 Nov 2026).
    if (r.status === 403 && r.data.error === "access_denied") return show("denied");
    show("login", said(r, "ขอรหัสจาก fittcore ไม่สำเร็จ ลองใหม่อีกครั้ง"));
  }

  // signIn is the widget's own ask for the token, without a press (DV, 30 Nov 2026): when
  // 📋 opens without one, and once when the one it had is gone. Where the company
  // fittcore approves by itself the list opens; elsewhere the route starts nothing and
  // the window asks for the press, with note as the reason.
  function signIn(note) {
    tk.autoSince = Date.now();
    show("connecting");
    ticketCall("POST", "login", null, { project: PROJECT, quiet: true }).then(function (r) { answered(r, note); });
  }

  // lost: the route has no token for the user any more (the app restarted, the 8 hours
  // are up) or fittcore refused it. The widget asks again by itself once; if the list
  // still does not come, the window asks the user, saying why.
  function lost(note) {
    if (tk.again) return show("login", note);
    tk.again = true;
    signIn(note);
  }

  function refreshState() {
    ticketCall("GET", "state").then(function (r) {
      if (follow(r)) return;
      if (r.status !== 200) return show("login", said(r, "ติดต่อ fittcore ไม่สำเร็จ ลองใหม่อีกครั้ง"));
      if (r.data.ready) return enter(r.data.name);
      if (r.data.pending) return approving(r.data.pending);
      signIn("");
    });
  }

  function startLogin() {
    tk.busy = true;
    renderTickets();
    ticketCall("POST", "login", null, { project: PROJECT }).then(function (r) { answered(r, ""); });
  }

  // poll asks the route whether the token came, at the pace fittcore set; the route
  // keeps the poll secret and keeps to that pace too. A challenge the fittcore approves
  // by itself that brings no token in AUTO_WAIT_MS is given up, and the window says so.
  function poll() {
    if (tk.polling) return;
    var wait = (tk.pending && tk.pending.interval) || 3000;
    tk.polling = setTimeout(function () {
      tk.polling = 0;
      if (tk.view !== "pending" && tk.view !== "connecting") return;
      var auto = tk.view === "connecting";
      if (auto && Date.now() - tk.autoSince > AUTO_WAIT_MS) return show("login", "เชื่อมต่อ fittcore ไม่สำเร็จ ลองอีกครั้ง");
      ticketCall("POST", "poll").then(function (r) {
        if (follow(r)) return;
        if (r.status === 200 && r.data.ready) return enter(r.data.name);
        if (r.status === 200 && r.data.pending) { tk.pending = r.data.pending; renderTickets(); return poll(); }
        if (r.status === 200 && r.data.denied) return auto ? show("denied") : show("login", "ไม่ได้รับอนุมัติใน fittcore");
        if (r.status === 200 && r.data.expired) return show("login", auto ? "เชื่อมต่อ fittcore ไม่สำเร็จ ลองอีกครั้ง" : "รหัสหมดอายุแล้ว ขอรหัสใหม่อีกครั้ง");
        poll();
      });
    }, wait);
  }

  function loadTickets(reset) {
    if (reset) { tk.cursor = null; }
    tk.loading = true;
    tk.error = "";
    renderTickets();
    ticketCall("GET", "list", { status: "all", cursor: reset ? "" : tk.cursor }).then(function (r) {
      tk.loading = false;
      if (follow(r)) return;
      if (r.status === 401 || r.status === 403) return lost(said(r, "สิทธิ์หมดอายุแล้ว ขอรหัสใหม่อีกครั้ง"));
      if (r.status !== 200 || !Array.isArray(r.data.tickets)) { tk.error = said(r, "โหลดรายการไม่สำเร็จ"); return renderTickets(); }
      tk.again = false;
      var fresh = r.data.tickets.filter(function (f) { return f && typeof f.id === "string"; });
      tk.items = reset ? fresh : tk.items.concat(fresh);
      tk.source = r.data.source || null;
      tk.cursor = r.data.next_cursor || null;
      var keep = {};
      tk.items.forEach(function (f) { if (f.status === "pending_send" && tk.sel[f.id]) keep[f.id] = true; });
      tk.sel = keep;
      renderTickets();
    });
  }

  function mode() { return (tk.source && tk.source.forward_mode) || "triage"; }
  function waiting() { return tk.items.filter(function (f) { return f.status === "pending_send"; }); }
  function others() { return tk.items.filter(function (f) { return f.status !== "pending_send"; }); }
  // stage: "doing" for what DV is working on (อยู่ระหว่างดำเนินการ), "done" for what a build
  // fixed (แก้ไขแล้ว), "" for the rest, which "ส่งแล้ว" lists with everything sent.
  function stage(f) {
    if (f.status === "received" || f.status === "in_progress" || f.status === "in_review") return "doing";
    if (f.status === "fixed" || f.status === "on_uat") return "done";
    return "";
  }
  function inStage(kind) { return tk.items.filter(function (f) { return stage(f) === kind; }); }
  function hint(f) { return typeof f.status === "string" && Object.prototype.hasOwnProperty.call(THINT, f.status) ? THINT[f.status] : ""; }
  // sendable: the user may send this draft. DV's fittcore lists every tester's drafts
  // (14 Dec 2026, asked with include_others_held=1) and says so in can_send; someone
  // else's comes back not_found if sent anyway. A fittcore older than can_send goes by
  // sender_is_me, and one without that too lists only the user's own, as before.
  function sendable(f) { return typeof f.can_send === "boolean" ? f.can_send : f.sender_is_me !== false; }
  function picked() { return waiting().filter(function (f) { return sendable(f) && tk.sel[f.id]; }).map(function (f) { return f.id; }); }
  function when(iso) {
    var d = new Date(iso);
    if (!iso || isNaN(d.getTime())) return "";
    try { return d.toLocaleString("th-TH", { dateStyle: "medium", timeStyle: "short" }); } catch (e) { return d.toLocaleString(); }
  }
  function pill(f) {
    return f.status_label ? "<span class='tpill " + (TPILL[f.status] || "wait") + "'>" + esc(f.status_label) + "</span>" : "";
  }
  function meta(f) {
    return "<span class='ttag'>" + (TCAT[f.category] || esc(f.category || "")) + "</span>" +
      (f.priority ? "<span class='ttag " + escq(f.priority) + "'>" + esc(f.priority) + "</span>" : "") +
      (f.page ? "<span class='tpath'>" + esc(f.page) + "</span>" : "") +
      (f.created_at ? "<span>" + esc(when(f.created_at)) + "</span>" : "");
  }
  function text(f) { return String(f.text || "").trim() || "(ไม่มีข้อความ)"; }
  // Who sent a ticket. DV's fittcore lists every ticket of the app's company (27 Nov 2026)
  // with sender_name (the account's name, or its e-mail; null once the account is gone) and
  // sender_is_me. A customer site's fittcore sends neither: then "" and the window reads as
  // it always did. The name is text the user set: it goes on the page through esc() only.
  function senderOf(f) {
    if (f.sender_is_me === true) return "คุณ";
    if (typeof f.sender_name === "string" && f.sender_name.trim()) return f.sender_name.trim().slice(0, 120);
    if (typeof f.sender_is_me === "boolean") return "ผู้ส่งที่ไม่มีบัญชีแล้ว";
    return "";
  }
  // shared: the list holds someone else's tickets, so the window is the app's, not mine.
  function shared() { return tk.items.some(function (f) { return f.sender_is_me === false; }); }
  // found: whether a ticket has every word of the search in its text, page, kind, status,
  // sender, DV's reply or build ("#24", "build 24"); case does not matter. Only what is
  // loaded is searched.
  function found(f, q) {
    var words = String(q || "").toLowerCase().split(/\s+/).filter(Boolean);
    if (!words.length) return true;
    var b = f.build_no == null ? "" : String(f.build_no);
    var hay = [text(f), f.page, f.category, TCAT[f.category], f.status_label, hint(f), senderOf(f), f.customer_reason,
      b ? "#" + b + " build " + b + " build #" + b : ""].map(function (v) { return typeof v === "string" ? v : ""; }).join("\n").toLowerCase();
    return words.every(function (w) { return hay.indexOf(w) >= 0; });
  }
  function searched(list) { return list.filter(function (f) { return found(f, tk.q); }); }
  // foundNote says how many the search found, and that it looks only at what is loaded.
  function foundNote(n, of) {
    if (!tk.q.trim()) return "";
    return "<p class='tfound' role='status'>พบ " + n + " จาก " + of + " รายการ" + (tk.cursor ? " · ค้นเฉพาะที่โหลดแล้ว" : "") + "</p>";
  }
  function notFound() {
    return "<div class='tempty'><b>ไม่พบ \u201c" + esc(tk.q.trim()) + "\u201d</b>ลองคำอื่น" + (tk.cursor ? " หรือกดโหลดเพิ่มแล้วค้นอีกครั้ง" : "") + "</div>";
  }
  // A ticket's pictures, fetched when the user asks, through the route.
  function imagesHTML(f) {
    var got = tk.images[f.id];
    if (!f.image_count) return "";
    if (!got) return "<button class='tlink' data-images='" + escq(f.id) + "'>ดูรูป (" + f.image_count + ")</button>";
    if (got === "loading") return "<span class='tpins'>กำลังโหลดรูป…</span>";
    if (typeof got === "string") return "<span class='tpins terr'>" + esc(got) + "</span>";
    return "<span class='timgs'>" + got.map(function (im) {
      var src = ticketURL("image", { id: f.id, image: im.image_id });
      return "<img src='" + escq(src) + "' alt='' data-zoom='" + escq(src) + "'>";
    }).join("") + "</span>";
  }
  function loadImages(id) {
    tk.images[id] = "loading";
    renderTickets();
    ticketCall("GET", "images", { id: id }).then(function (r) {
      if (follow(r)) return;
      tk.images[id] = r.status === 200 && Array.isArray(r.data.images) ? r.data.images : said(r, "โหลดรูปไม่สำเร็จ");
      renderTickets();
    });
  }

  function renderTickets() {
    if (!TICKETS) return;
    var ready = tk.view === "ready";
    // "รอส่ง" and the 📋 badge count what the user can send (DV, 14 Dec 2026).
    var n = ready ? waiting().filter(sendable).length : 0;
    tbadge.textContent = String(n);
    tbadge.hidden = n === 0;
    if (tscrim.hidden) return;
    var title = ready && shared() ? "ticket ของแอปนี้" : "ticket ของฉัน";
    thead.textContent = "📋 " + title;
    tmodal.setAttribute("aria-label", title);
    ttabs.forEach(function (b) {
      var current = b.getAttribute("data-tab") === tk.tab;
      b.classList.toggle("on", current);
      b.setAttribute("aria-selected", current ? "true" : "false");
      b.disabled = !ready;
    });
    root.querySelector(".tn-new").textContent = ready ? String(n) : "";
    root.querySelector(".tn-sent").textContent = ready ? String(others().length) : "";
    root.querySelector(".tn-doing").textContent = ready ? String(inStage("doing").length) : "";
    root.querySelector(".tn-done").textContent = ready ? String(inStage("done").length) : "";
    tfind.hidden = !ready || !!tk.error || !!tk.confirm;
    tsrc.innerHTML = ready
      ? "อนุมัติโดย <b>" + esc(tk.name || "บัญชี fittcore ของคุณ") + "</b> · <button class='tlink' data-act='reload'>โหลดใหม่</button> · <button class='tlink' data-act='logout'>เลิกใช้สิทธิ์นี้</button>"
      : "รายการจาก fittcore ของบริษัทคุณ";
    tfoot.hidden = true;
    if (tk.view === "closed") {
      tbody.innerHTML = "<div class='tempty'><b>ยังไม่เปิดใช้</b>ตอนนี้ยังดูและส่ง ticket จากหน้านี้ไม่ได้ ทีม DV จะแจ้งสถานะ feedback ให้ทราบ</div>";
      return;
    }
    if (tk.view === "applogin") {
      tbody.innerHTML = "<div class='tempty'><b>ล็อกอินแอปก่อน</b>ล็อกอินแอปนี้ด้วยบัญชี fittcore ของบริษัท แล้วเปิด 📋 อีกครั้ง</div>";
      return;
    }
    if (tk.view === "connecting") {
      tbody.innerHTML = "<div class='tempty' role='status'>กำลังเชื่อมต่อ fittcore…</div>";
      return;
    }
    if (tk.view === "denied") {
      tbody.innerHTML = "<div class='tlogin'><b>ล็อกอิน fittcore ด้วยบัญชีของบริษัทก่อน</b>" +
        "<p>fittcore ของบริษัทยังไม่รู้จักบัญชีที่คุณใช้แอปนี้อยู่ ล็อกอิน fittcore ด้วยบัญชีของบริษัท แล้วกดลองอีกครั้ง</p>" +
        "<button class='send tgo' data-act='login'" + (tk.busy ? " disabled" : "") + ">" + (tk.busy ? "กำลังเชื่อมต่อ…" : "ลองอีกครั้ง") + "</button></div>";
      return;
    }
    if (tk.view === "login") {
      tbody.innerHTML = "<div class='tlogin'><b>ขอสิทธิ์จาก fittcore ก่อน</b>" +
        "<p>ระบบจะขอรหัสให้บัญชีที่คุณล็อกอินแอปอยู่ คุณต้องเป็น admin ของบริษัท และอนุมัติด้วยบัญชีเดียวกันใน fittcore</p>" +
        (tk.note ? "<p class='terr'>" + esc(tk.note) + "</p>" : "") +
        "<button class='send tgo' data-act='login'" + (tk.busy ? " disabled" : "") + ">" + (tk.busy ? "กำลังขอรหัส…" : "ขอรหัสอนุมัติ") + "</button></div>";
      return;
    }
    if (tk.view === "pending" && tk.pending) {
      tbody.innerHTML = "<div class='tlogin'><b>อนุมัติใน fittcore</b>" +
        "<p>เปิดหน้าอนุมัติ ล็อกอินด้วยบัญชีเดียวกับที่ใช้แอปนี้ ตรวจว่ารหัสตรงกับที่เห็นตรงนี้ แล้วกด \"อนุมัติ\"</p>" +
        "<span class='tcode'>" + esc(tk.pending.code) + "</span>" +
        "<a class='send tgo' href='" + escq(tk.pending.url) + "' target='_blank' rel='noopener'>เปิดหน้าอนุมัติ</a>" +
        "<p class='tpins'>รอการอนุมัติ… รหัสหมดอายุ " + esc(when(new Date(tk.pending.expires).toISOString())) + "</p></div>";
      return;
    }
    if (!ready) { tbody.innerHTML = "<div class='tempty'>กำลังโหลด…</div>"; return; }
    if (tk.error) {
      tbody.innerHTML = "<div class='tempty'><b class='terr'>" + esc(tk.error) + "</b><button class='tlink' data-act='reload'>ลองโหลดใหม่</button></div>";
      return;
    }
    if (tk.tab === "new") renderWaiting();
    else if (tk.tab === "sent") renderOthers();
    else if (tk.tab === "doing") renderStage("doing");
    else renderStage("done");
  }

  function more() {
    return tk.cursor ? "<p class='tmore'><button class='tlink' data-act='more'" + (tk.loading ? " disabled" : "") + ">" +
      (tk.loading ? "กำลังโหลด…" : "โหลดเพิ่ม") + "</button></p>" : "";
  }

  function renderWaiting() {
    if (tk.confirm) return renderConfirm();
    var all = waiting();
    var list = searched(all);
    var h = tk.flash ? "<p class='tflash' role='status'>" + esc(tk.flash) + "</p>" : "";
    if (mode() === "auto") h += "<p class='tpins'>แอปนี้ส่ง feedback ให้ DV อัตโนมัติ ไม่ต้องกดส่ง</p>";
    if (mode() === "off") h += "<p class='tpins'>บริษัทปิดการส่ง feedback ต่อไว้</p>";
    h += foundNote(list.length, all.length);
    if (!list.length) {
      tbody.innerHTML = h + (tk.loading && !tk.items.length ? "<div class='tempty'>กำลังโหลด…</div>"
        : all.length ? notFound() : "<div class='tempty'><b>ไม่มี ticket ที่รอส่ง</b>กด 💬 เพื่อเขียน ticket ใหม่</div>") + more();
      return;
    }
    var canSend = mode() === "triage";
    // "เลือกทั้งหมด" is every draft of the user's that the search shows; someone else's
    // draft is theirs to send (DV, 14 Dec 2026).
    var own = list.filter(sendable);
    var every = own.length > 0 && own.every(function (f) { return tk.sel[f.id]; });
    if (canSend && own.length) {
      h += "<div class='tlisthead'><label class='tselall'><input type='checkbox' data-all" + (every ? " checked" : "") +
        "> " + (own.length < list.length ? "เลือกของฉันทั้งหมด" : "เลือกทั้งหมด") + "</label><span>เขียนไว้แล้ว ยังไม่ได้ส่งไปฐานกลาง</span></div>";
    }
    h += "<ul class='tlist'>";
    list.forEach(function (f) {
      var mine = sendable(f);
      var on = mine && !!tk.sel[f.id];
      // Whose draft it is, on every row fittcore names a sender: the user's own as
      // "โดย <name> (คุณ)", someone else's, read-only, as "ร่างของ <name> — ผู้เขียนต้องกดส่งเอง".
      var who = f.sender_is_me === true && typeof f.sender_name === "string" && f.sender_name.trim()
        ? f.sender_name.trim().slice(0, 120) + " (คุณ)" : senderOf(f);
      var body = "<span class='tmain'><span class='tmeta'>" + meta(f) + pill(f) + "</span><span class='ttxt'>" + esc(text(f)) + "</span>" +
        (!mine && f.sender_is_me !== true ? "<span class='tro'>ร่างของ " + esc(senderOf(f)) + " — ผู้เขียนต้องกดส่งเอง</span>"
          : who ? "<span class='tby'>โดย " + esc(who) + "</span>" : "") + "</span>";
      h += "<li class='tk" + (on ? " on" : "") + (mine ? "" : " ro") + "'>" +
        (canSend && mine ? "<label class='tpick'><input type='checkbox' data-pick='" + escq(f.id) + "'" + (on ? " checked" : "") + ">" + body + "</label>" : body) +
        "<div class='tunder'>" + imagesHTML(f) + "</div></li>";
    });
    tbody.innerHTML = h + "</ul>" + more();
    if (!canSend || !own.length) return;
    var n = picked().length;
    tfoot.hidden = false;
    tfoot.innerHTML = "<span class='tinfo'>เลือก " + n + " จาก " + own.length + " รายการ" + (own.length < list.length ? "ของคุณ" : "") + "</span>" +
      "<button class='send tgo' data-act='ask'" + (n ? "" : " disabled") + ">ส่งไปฐานกลาง" + (n ? " (" + n + ")" : "") + "</button>";
  }

  // newKey is the Idempotency-Key of one press of "ยืนยันส่ง": a retry after a
  // network failure sends it again, a new press gets a new one.
  function newKey() {
    var a = new Uint8Array(18);
    try { crypto.getRandomValues(a); } catch (e) { for (var i = 0; i < a.length; i++) a[i] = Math.floor(Math.random() * 256); }
    return btoa(String.fromCharCode.apply(null, a)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }

  function renderConfirm() {
    var c = tk.confirm;
    var h = "<div class='tconfirm'><h4>ส่ง " + c.ids.length + " ticket ไปฐานกลาง?</h4>" +
      "<p>ticket เหล่านี้จะออกจากบริษัทคุณไปถึงทีม DV ส่งแล้วดึงกลับไม่ได้</p><ul class='tlist'>";
    c.ids.forEach(function (id) {
      var f = tk.items.filter(function (x) { return x.id === id; })[0];
      if (f) h += "<li class='tk'><span class='tmain'><span class='tmeta'>" + meta(f) + "</span><span class='ttxt'>" + esc(text(f)) + "</span></span></li>";
    });
    tbody.innerHTML = h + "</ul>" + (c.error ? "<p class='terr'>" + esc(c.error) + "</p>" : "") + "</div>";
    tfoot.hidden = false;
    tfoot.innerHTML = "<button class='tghost' data-act='back'" + (tk.busy ? " disabled" : "") + ">กลับไปเลือก</button>" +
      "<button class='send tgo' data-act='send'" + (tk.busy ? " disabled" : "") + ">" +
      (tk.busy ? "กำลังส่ง…" : c.error ? "ลองส่งอีกครั้ง" : "ยืนยันส่ง " + c.ids.length + " รายการ") + "</button>";
  }

  function sendPicked() {
    var c = tk.confirm;
    tk.busy = true;
    renderTickets();
    ticketCall("POST", "submit", null, { ticket_ids: c.ids, key: c.key }).then(function (r) {
      tk.busy = false;
      if (follow(r)) return;
      if (r.status === 401 || r.status === 403) {
        // The same press once the token is back: the route never took it.
        c.error = "เชื่อมต่อ fittcore ใหม่แล้ว กดส่งอีกครั้ง";
        if (tk.again) tk.confirm = null;
        return lost(said(r, "สิทธิ์หมดอายุแล้ว ขอรหัสใหม่แล้วส่งอีกครั้ง"));
      }
      if (r.status !== 200 || !Array.isArray(r.data.results)) {
        // A network failure or a busy fittcore: the same press, so the same key.
        c.error = said(r, r.status === 0 ? "ส่งไม่สำเร็จ เครือข่ายขัดข้อง" : "ส่งไม่สำเร็จ");
        return renderTickets();
      }
      var count = {};
      r.data.results.forEach(function (x) { count[x.result] = (count[x.result] || 0) + 1; });
      var parts = [];
      if (count.queued) parts.push("ส่งแล้ว " + count.queued + " รายการ");
      if (count.already_sent) parts.push("ส่งไปก่อนหน้าแล้ว " + count.already_sent);
      if (count.auto) parts.push("ส่งอัตโนมัติแล้ว " + count.auto);
      if (count.not_allowed) parts.push("ส่งไม่ได้ " + count.not_allowed);
      if (count.not_found) parts.push("ไม่พบ " + count.not_found);
      tk.confirm = null;
      tk.sel = {};
      tk.tab = "sent";
      tk.flash = parts.join(" · ") + " ✓";
      loadTickets(true);
    });
  }

  // row is one sent ticket: its words, kind, page, when it was sent and by whom, its
  // status as fittcore words it with a plain line under it, and, opened, the rest of it.
  // A line parts it from the next (DV, 30 Nov 2026: the list read as one block).
  function row(f) {
    var open = !!tk.open[f.id];
    var who = senderOf(f);
    var why = hint(f);
    var h = "<button class='trow' data-open='" + escq(f.id) + "' aria-expanded='" + open + "'><span class='ttitle'>" + esc(text(f)) +
      "<small>" + (TCAT[f.category] || esc(f.category || "")) + (f.page ? " · " + esc(f.page) : "") +
      (f.sent_at ? " · ส่งเมื่อ " + esc(when(f.sent_at)) : "") + (who ? " · โดย " + esc(who) : "") + "</small>" +
      (why ? "<small class='thint'>" + esc(why) + "</small>" : "") + "</span>" + pill(f) + "</button>";
    if (open) {
      h += "<div class='tdetail'><p>" + esc(text(f)) + "</p>" +
        (f.status === "closed" && f.customer_reason ? "<p class='treply'><b>จาก DV</b> " + esc(f.customer_reason) + "</p>" : "") +
        "<p class='tpins'>เขียนเมื่อ " + esc(when(f.created_at)) + "</p>" +
        (who ? "<p class='tpins'>ส่งโดย " + esc(who) + "</p>" : "") + imagesHTML(f) + "</div>";
    }
    return h;
  }

  function renderOthers() {
    var all = others();
    // With other people's tickets in the list, "เฉพาะของฉัน" keeps only the user's own.
    var canFilter = shared();
    var mine = canFilter && tk.mine ? all.filter(function (f) { return f.sender_is_me === true; }) : all;
    var list = searched(mine);
    var h = tk.flash ? "<p class='tflash' role='status'>" + esc(tk.flash) + "</p>" : "";
    if (canFilter) {
      h += "<div class='tlisthead'><label class='tselall'><input type='checkbox' data-mine" + (tk.mine ? " checked" : "") +
        "> เฉพาะของฉัน</label><span>" + list.length + " จาก " + all.length + " รายการ</span></div>";
    } else h += foundNote(list.length, all.length);
    if (!list.length) {
      tbody.innerHTML = h + (!all.length ? "<div class='tempty'><b>ยังไม่มี ticket ที่ส่งไป</b>ticket ที่ส่งไปฐานกลางแล้วจะขึ้นที่นี่ พร้อมสถานะ</div>"
        : !mine.length ? "<div class='tempty'><b>คุณยังไม่ได้ส่ง ticket</b>ticket ที่คุณส่งไปฐานกลางแล้วจะขึ้นที่นี่ พร้อมสถานะ</div>"
        : notFound()) + more();
      return;
    }
    list.forEach(function (f) { h += row(f); });
    tbody.innerHTML = h + more();
  }

  // How many of a build's tickets are of each kind, for its header (DV, 30 Nov 2026):
  // " (bug 2 · feature 5 · style 1)". A kind with none is left out; a build with none, no
  // brackets. Any other kind (🐞's "error") follows the three under its own word, escaped.
  function tally(list) {
    var n = Object.create(null), seen = ["bug", "feature", "style"];
    list.forEach(function (f) {
      var c = typeof f.category === "string" ? f.category : "";
      if (!c) return;
      if (!n[c]) { n[c] = 0; if (seen.indexOf(c) < 0) seen.push(c); }
      n[c]++;
    });
    var parts = [];
    seen.forEach(function (c) { if (n[c]) parts.push(esc(c) + " " + n[c]); });
    return parts.length ? " (" + parts.join(" · ") + ")" : "";
  }

  // renderStage lists what DV is working on ("doing", อยู่ระหว่างดำเนินการ) or what a build
  // fixed ("done", แก้ไขแล้ว), the latter by build, newest first, each build headed by its
  // count of each kind (DV, 30 Nov 2026: these two tabs replace the build history tab).
  function renderStage(kind) {
    var all = inStage(kind);
    var list = searched(all);
    var h = foundNote(list.length, all.length);
    if (!list.length) {
      tbody.innerHTML = h + (all.length ? notFound() : kind === "doing"
        ? "<div class='tempty'><b>ไม่มีเรื่องที่อยู่ระหว่างดำเนินการ</b>เรื่องที่ทีม DV รับไปแล้วจะขึ้นที่นี่ พร้อมสถานะ</div>"
        : "<div class='tempty'><b>ยังไม่มีเรื่องที่แก้ไขแล้ว</b>เรื่องที่แก้เสร็จจะขึ้นที่นี่ แยกตามรอบ build</div>") + more();
      return;
    }
    if (kind === "doing") {
      list.forEach(function (f) { h += row(f); });
      tbody.innerHTML = h + more();
      return;
    }
    var builds = Object.create(null);
    var order = [];
    var loose = [];
    list.forEach(function (f) {
      if (f.build_no == null) { loose.push(f); return; }
      var n = String(f.build_no);
      if (!builds[n]) { builds[n] = []; order.push(n); }
      builds[n].push(f);
    });
    order.sort(function (a, b) { return (Number(b) || 0) - (Number(a) || 0); });
    h += "<ol class='ttl'>";
    order.forEach(function (n, i) {
      h += "<li class='tver'><span class='tvtag" + (i ? " old" : "") + "'>#" + esc(n) + "</span><div><h4>build #" + esc(n) + tally(builds[n]) + "</h4>";
      builds[n].forEach(function (f) { h += row(f); });
      h += "</div></li>";
    });
    if (loose.length) {
      h += "<li class='tver'><span class='tvtag old'>–</span><div><h4>ไม่ระบุ build" + tally(loose) + "</h4>";
      loose.forEach(function (f) { h += row(f); });
      h += "</div></li>";
    }
    tbody.innerHTML = h + "</ol>" + more();
  }


  // showTicketButton puts 📋 left of 💬 (🐞 moves one further left), or takes it away.
  function showTicketButton(on) {
    tfab.hidden = !on;
    if (on) efab.classList.add("shift");
    else efab.classList.remove("shift");
  }

  function closeTickets() {
    tscrim.hidden = true;
    tk.confirm = null;
    // A site that turned out not to offer the window keeps no button that cannot work.
    if (tk.view === "closed") { showTicketButton(false); fab.focus(); return; }
    tfab.focus();
  }

  if (TICKETS) {
    // 📋 shows only when the app's route says the window is open: the app's server
    // turned it on (FITT_TICKET_WINDOW=1) and its company fittcore has the widget API.
    ticketCall("GET", "open").then(function (r) {
      if (r.status === 200 && r.data.open === true) showTicketButton(true);
    });
    tfab.addEventListener("click", function () {
      panel.hidden = true;
      epanel.hidden = true;
      tscrim.hidden = false;
      tk.flash = "";
      if (tk.view === "ready") loadTickets(true);
      else if (tk.view === "pending" || tk.view === "connecting") renderTickets();
      else { tk.view = ""; renderTickets(); refreshState(); }
      tclose.focus();
    });
    tclose.addEventListener("click", closeTickets);
    tscrim.addEventListener("click", function (e) { if (e.target === tscrim) closeTickets(); });
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape" && !tscrim.hidden && zoom.hidden) closeTickets();
    });
    ttabs.forEach(function (b) {
      b.addEventListener("click", function () {
        tk.tab = b.getAttribute("data-tab");
        tk.confirm = null;
        if (tk.tab !== "sent") tk.flash = "";
        renderTickets();
      });
    });
    // The search box stays put while the list under it is drawn again, so typing keeps
    // its place; Escape empties it before it closes the window.
    tq.addEventListener("input", function () {
      tk.q = tq.value;
      renderTickets();
    });
    tq.addEventListener("keydown", function (e) {
      if (e.key !== "Escape" || !tq.value) return;
      e.stopPropagation();
      tq.value = "";
      tk.q = "";
      renderTickets();
    });
    tsrc.addEventListener("click", function (e) {
      var b = e.target.closest("button");
      if (!b) return;
      if (b.getAttribute("data-act") === "reload") loadTickets(true);
      if (b.getAttribute("data-act") === "logout") {
        ticketCall("POST", "logout").then(function (r) {
          if (follow(r)) return;
          tk.items = []; tk.sel = {}; tk.images = {};
          show("login");
        });
      }
    });
    tbody.addEventListener("change", function (e) {
      var el = e.target;
      if (el.hasAttribute("data-mine")) tk.mine = el.checked;
      else if (el.hasAttribute("data-all")) searched(waiting()).filter(sendable).forEach(function (f) { tk.sel[f.id] = el.checked; });
      else if (el.getAttribute("data-pick")) tk.sel[el.getAttribute("data-pick")] = el.checked;
      else return;
      renderTickets();
      var again = el.hasAttribute("data-mine") ? tbody.querySelector("[data-mine]")
        : el.hasAttribute("data-all") ? tbody.querySelector("[data-all]")
        : tbody.querySelector("[data-pick='" + el.getAttribute("data-pick") + "']");
      if (again) again.focus();
    });
    tbody.addEventListener("click", function (e) {
      var img = e.target.closest("img[data-zoom]");
      if (img) return openZoom(img.getAttribute("data-zoom"));
      var b = e.target.closest("button");
      if (!b) return;
      var act = b.getAttribute("data-act");
      if (act === "login") startLogin();
      else if (act === "reload") loadTickets(true);
      else if (act === "more") loadTickets(false);
      else if (b.getAttribute("data-images")) loadImages(b.getAttribute("data-images"));
      else if (b.getAttribute("data-open")) {
        var id = b.getAttribute("data-open");
        tk.open[id] = !tk.open[id];
        renderTickets();
        var again = tbody.querySelector("[data-open='" + id + "']");
        if (again) again.focus();
      }
    });
    tfoot.addEventListener("click", function (e) {
      var b = e.target.closest("button");
      if (!b || b.disabled) return;
      var act = b.getAttribute("data-act");
      if (act === "ask") { tk.confirm = { ids: picked(), key: newKey(), error: "" }; renderTickets(); }
      else if (act === "back") { tk.confirm = null; renderTickets(); }
      else if (act === "send" && tk.confirm) sendPicked();
    });
  }

  fab.addEventListener("click", function () {
    epanel.hidden = true; // don't overlap the error panel
    panel.hidden = !panel.hidden;
    if (panel.hidden) {
      stopPointing();
      stopCrop();
    }
  });

  root.querySelectorAll(".cat .chip").forEach(function (c) {
    c.addEventListener("click", function () {
      root.querySelectorAll(".cat .chip").forEach(function (x) { x.classList.remove("on"); });
      c.classList.add("on");
      category = c.getAttribute("data-cat");
    });
  });
  root.querySelectorAll(".prio .chip").forEach(function (c) {
    c.addEventListener("click", function () {
      root.querySelectorAll(".prio .chip").forEach(function (x) { x.classList.remove("on"); });
      c.classList.add("on");
      priority = c.getAttribute("data-prio");
    });
  });

  // --- 🎤 speech to text --------------------------------------------------------
  // The browser's own speech recognition, in Thai; where it has none, no 🎤 shows.
  var SR = window.SpeechRecognition || window.webkitSpeechRecognition;
  var MIC_NEEDS_HTTPS = "ไมค์ใช้ได้เมื่อเปิดผ่าน https";
  var MIC_FLAG = "chrome://flags/#unsafely-treat-insecure-origin-as-secure";
  // copyText puts text on the clipboard the old way, which an http page still may.
  function copyText(text) {
    try {
      var t = document.createElement("textarea");
      t.value = text;
      t.setAttribute("readonly", "");
      t.style.position = "fixed";
      t.style.opacity = "0";
      document.body.appendChild(t);
      t.select();
      var ok = document.execCommand("copy");
      document.body.removeChild(t);
      return ok;
    } catch (e) { return false; }
  }
  function wireMic(btn, field) {
    if (!SR) return;
    btn.hidden = false;
    // A browser gives a page the microphone only over https or on localhost: on an http
    // page the 🎤 says so, rather than listen to nothing (DV, 27 Nov 2026), and how to have
    // it anyway in Chrome: the flag that treats this page's origin as secure (copied, since
    // a page cannot link to chrome://). With the flag on, the page is secure and it listens.
    if (!window.isSecureContext) {
      btn.classList.add("off");
      btn.title = MIC_NEEDS_HTTPS;
      btn.setAttribute("aria-label", MIC_NEEDS_HTTPS);
      btn.addEventListener("click", function () {
        var copied = copyText(MIC_FLAG);
        setStatus(MIC_NEEDS_HTTPS + " · ใน Chrome เปิด " + MIC_FLAG + (copied ? " (คัดลอกให้แล้ว วางในช่องที่อยู่)" : "") +
          " ใส่ " + location.origin + " เลือก Enabled แล้วกด Relaunch", "err");
      });
      return;
    }
    var rec = null;
    btn.addEventListener("click", function () {
      if (rec) { rec.stop(); return; }
      rec = new SR();
      rec.lang = "th-TH";
      rec.interimResults = true;
      rec.continuous = false;
      var before = field.value ? field.value.replace(/\s*$/, " ") : "";
      rec.onresult = function (e) {
        var heard = "";
        for (var i = 0; i < e.results.length; i++) heard += e.results[i][0].transcript;
        field.value = before + heard;
      };
      rec.onerror = function (e) {
        setStatus(e && e.error === "not-allowed" ? "เบราว์เซอร์ยังไม่อนุญาตให้ใช้ไมค์" : "ฟังเสียงไม่สำเร็จ ลองอีกครั้งนะ", "err");
      };
      rec.onend = function () { rec = null; btn.classList.remove("on"); field.focus(); };
      btn.classList.add("on");
      setStatus("", "");
      try { rec.start(); } catch (err) { rec = null; btn.classList.remove("on"); }
    });
  }

  // --- 💬 assistant -------------------------------------------------------------
  // Where the app's route has an AI behind it (FITT_FEEDBACK_AI_URL), the customer
  // talks with it: it asks back what it needs and drafts the change as a request,
  // which fills the form below for the customer to check and send as usual. The AI's
  // words are shown as text. Without it, or after "เขียนคำขอเอง", the form is as before.
  var chatEl = root.querySelector(".chat");
  var logEl = root.querySelector(".log");
  var askIn = root.querySelector(".askin");
  var askGo = root.querySelector(".askgo");
  var fhead = root.querySelector(".fhead");
  var ftail = root.querySelector(".ftail");
  var noteLbl = root.querySelector(".notelbl");
  var back = root.querySelector(".back");
  var ai = { on: false, messages: [], busy: false, files: [], warned: false };
  var nudged = false; // asked once where a short report is about
  var fromDraft = false; // the note is the 💬 assistant's draft
  var attsEl = root.querySelector(".atts");
  var fileIn = root.querySelector(".filein");
  var GREETING = "อยากให้แก้อะไร เล่าได้เลยครับ บอกด้วยว่าอยู่ตรงไหน (กด 📍 ชี้บนหน้าได้) และอยากให้เป็นแบบไหน จะพิมพ์หรือกด 🎤 พูดก็ได้";
  // Why the AI did not answer, as the route says (DV, 5 Dec 2026): its key refused (401),
  // too many asks for now (429), or the AI down (5xx) or not reached.
  var ASSIST_FAILED = {
    ai_key_refused: "ผู้ช่วย AI ใช้ไม่ได้ตอนนี้ เพราะระบบ AI ไม่รับ key ของแอปนี้ แจ้งผู้ดูแลระบบ หรือกด \"เขียนคำขอเอง\"",
    ai_busy: "ตอนนี้มีการใช้ผู้ช่วย AI มาก รอสักครู่แล้วส่งอีกครั้ง หรือกด \"เขียนคำขอเอง\"",
    ai_unreachable: "ระบบ AI ขัดข้องชั่วคราว ลองส่งอีกครั้ง หรือกด \"เขียนคำขอเอง\"",
    other: "ผู้ช่วยตอบไม่ได้ตอนนี้ ลองส่งอีกครั้ง หรือกด \"เขียนคำขอเอง\"",
  };

  function assistCall(body) {
    return fetch(TICKETS + (TICKETS.indexOf("?") >= 0 ? "&op=assist" : "?op=assist"), {
      method: "POST", credentials: "same-origin",
      headers: jsonHeaders(TICKETS), body: JSON.stringify(body),
    }).then(function (res) {
      return res.json().then(function (data) { return { status: res.status, data: data || {} }; },
        function () { return { status: res.status, data: {} }; });
    }, function () { return { status: 0, data: {} }; });
  }
  function say(kind, text) {
    var bubble = document.createElement("div");
    bubble.className = "msg " + kind;
    bubble.textContent = text;
    logEl.appendChild(bubble);
    logEl.scrollTop = logEl.scrollHeight;
    return bubble;
  }
  function chatMode(on) {
    chatEl.hidden = !on;
    back.hidden = true;
    fhead.hidden = on;
    ftail.hidden = on;
    noteLbl.textContent = "สิ่งที่อยากให้แก้";
  }
  function startChat() {
    ai.messages = [];
    ai.files = [];
    ai.warned = false;
    renderAtts();
    logEl.textContent = "";
    say("bot", GREETING);
    chatMode(true);
  }
  function pick(group, attr, value) {
    root.querySelectorAll("." + group + " .chip").forEach(function (x) {
      x.classList.toggle("on", x.getAttribute(attr) === value);
    });
  }
  function useDraft(d) {
    category = d.category; priority = d.priority;
    pick("cat", "data-cat", d.category);
    pick("prio", "data-prio", d.priority);
    noteEl.value = d.text;
    fromDraft = true;
    noteLbl.textContent = "คำขอแก้ที่จะส่ง (แก้ได้)";
    fhead.hidden = false;
    ftail.hidden = false;
    // The draft and the send button sit below the chat: bring them into view.
    ftail.scrollIntoView({ block: "nearest", behavior: "smooth" });
  }
  function ask() {
    var text = (askIn.value || "").trim();
    if (!text || ai.busy) return;
    ai.messages.push({ role: "user", text: text.slice(0, 2000) });
    say("me", text);
    askIn.value = "";
    ai.busy = true;
    askGo.disabled = true;
    var wait = say("note", "กำลังคิด…");
    Promise.all(shots).then(function () {
      return assistCall({
        messages: ai.messages.slice(-20),
        context: {
          page: location.pathname + (screenName(document) ? " · หน้าจอ \"" + screenName(document) + "\"" : ""),
          pins: pins.map(function (p) { return [p.label, p.note].filter(Boolean).join(" — "); }),
        },
        files: chatFiles(),
      });
    }).then(function (r) {
      wait.remove();
      if (r.status === 200 && typeof r.data.reply === "string") {
        ai.messages.push({ role: "assistant", text: r.data.reply });
        say("bot", r.data.reply);
        // What the route says about the files (one the AI did not get, pictures it
        // refused) is a note: it is not part of the chat the AI gets back.
        if (typeof r.data.notice === "string") say("note", r.data.notice);
        if (r.data.draft) useDraft(r.data.draft);
        return;
      }
      ai.messages.pop(); // not answered: it can be asked again
      say("note", Object.prototype.hasOwnProperty.call(ASSIST_FAILED, r.data.error) ? ASSIST_FAILED[r.data.error] : ASSIST_FAILED.other);
    }).finally(function () {
      ai.busy = false;
      askGo.disabled = false;
      askIn.focus();
    });
  }
  // --- 📎 pictures and documents in the chat ------------------------------------
  // The AI reads what the customer attaches, with the page's crops and pins. Pictures
  // also go to the team in the report (pinsFromChat); a document the AI reads, and its
  // draft says what the team needs from it.
  // A spec for a new menu or section often comes as Excel or Word: the AI reads their
  // text; like a PDF, they don't go in the report.
  var XLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet";
  var DOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document";
  var PDF = "application/pdf";
  var ATTACH_TYPES = ["image/png", "image/jpeg", "image/webp", "application/pdf", "text/plain", "text/csv", XLSX, DOCX];
  var ATTACH_MAX = 9 * 1024 * 1024; // everything the AI gets in one turn, before base64
  var HIDDEN_NOTE = "ไฟล์ที่แนบจะถูกส่งให้ระบบ AI อ่านทั้งไฟล์ เนื้อหาที่ซ่อนอยู่ในไฟล์ (เช่น ชีตหรือแถวที่ซ่อน คอมเมนต์) อาจถูกส่งไปด้วย ถ้ามีข้อมูลที่ไม่อยากส่ง ให้เอาออกจากไฟล์ก่อนแนบครับ";
  function attachedSize() {
    var n = 0;
    ai.files.forEach(function (f) { n += f.size; });
    return n;
  }
  function attach(file) {
    var name = (file.name || "รูปที่วาง.png").slice(0, 200);
    var type = /\.xlsx$/i.test(name) ? XLSX : /\.docx$/i.test(name) ? DOCX :
      file.type || (/\.csv$/i.test(name) ? "text/csv" : /\.txt$/i.test(name) ? "text/plain" : "");
    if (/\.(doc|xls|pptx?)$/i.test(name)) { say("note", "ไฟล์ .doc, .xls หรือ PowerPoint ให้บันทึกเป็น .docx, .xlsx หรือ PDF ก่อน แล้วแนบใหม่นะครับ"); return; }
    if (/\.(xlsm|xltm|docm|dotm)$/i.test(name)) { say("note", "ไฟล์ที่มี macro ให้บันทึกเป็น .xlsx หรือ .docx ธรรมดาก่อน แล้วแนบใหม่นะครับ"); return; }
    if (ATTACH_TYPES.indexOf(type) < 0) { say("note", "แนบได้เฉพาะรูป, PDF, Excel, Word หรือไฟล์ข้อความครับ"); return; }
    if (ai.files.length >= 5) { say("note", "แนบได้ไม่เกิน 5 ไฟล์ครับ"); return; }
    if (attachedSize() + file.size > ATTACH_MAX) { say("note", "ไฟล์ใหญ่เกินไป แนบรวมกันได้ไม่เกิน 9 MB ครับ"); return; }
    var reader = new FileReader();
    reader.onload = function () {
      var url = String(reader.result);
      ai.files.push({ name: name, type: type, data: url.slice(url.indexOf(",") + 1), size: file.size,
        url: type.indexOf("image/") === 0 ? url : "" });
      renderAtts();
      // A document goes to the AI whole, with what it hides (Sarunporn, 14 Dec 2026): said
      // once a chat, at the first one.
      if ([PDF, XLSX, DOCX].indexOf(type) >= 0 && !ai.warned) {
        ai.warned = true;
        say("note", HIDDEN_NOTE);
      }
    };
    reader.readAsDataURL(file);
  }
  function renderAtts() {
    attsEl.textContent = "";
    ai.files.forEach(function (f, i) {
      var chip = document.createElement("div");
      chip.className = "att";
      if (f.url) { var img = document.createElement("img"); img.src = f.url; img.alt = ""; chip.appendChild(img); }
      var label = document.createElement("span");
      label.textContent = (f.url ? "" : "📄 ") + f.name;
      chip.appendChild(label);
      var x = document.createElement("button");
      x.textContent = "✕";
      x.title = "เอาออก";
      x.addEventListener("click", function () { ai.files.splice(i, 1); renderAtts(); });
      chip.appendChild(x);
      attsEl.appendChild(chip);
    });
  }
  // What the AI gets: the customer's files, then the pictures of the page's pins and
  // crops while they fit in the same budget.
  function chatFiles() {
    var files = ai.files.map(function (f) { return { name: f.name, type: f.type, data: f.data }; });
    var room = ATTACH_MAX - attachedSize();
    pins.forEach(function (p, i) {
      var shot = p.region_shot || "";
      var data = shot.slice(shot.indexOf(",") + 1);
      if (!shot || files.length >= 10 || data.length * 3 / 4 > room) return;
      room -= data.length * 3 / 4;
      files.push({ name: "จุดที่ " + (i + 1) + ".png", type: "image/png", data: data });
    });
    return files;
  }
  // A picture as the payload's pins carry them: PNG, its longest side at most 1600px.
  function toPNG(url) {
    return new Promise(function (done) {
      var img = new Image();
      img.onload = function () {
        var k = Math.min(1, 1600 / Math.max(img.naturalWidth, img.naturalHeight));
        var c = document.createElement("canvas");
        c.width = Math.max(1, Math.round(img.naturalWidth * k));
        c.height = Math.max(1, Math.round(img.naturalHeight * k));
        c.getContext("2d").drawImage(img, 0, 0, c.width, c.height);
        done({ url: c.toDataURL("image/png"), w: c.width, h: c.height });
      };
      img.onerror = function () { done(null); };
      img.src = url;
    });
  }
  // The pictures attached in the chat, for the report.
  function pinsFromChat() {
    return Promise.all(ai.files.filter(function (f) { return f.url; }).map(function (f) {
      return toPNG(f.url).then(function (p) {
        return p && { selector: "region", label: attachedLabel(f.name), note: "", box: { x: 0, y: 0, w: p.w, h: p.h }, region_shot: p.url };
      });
    })).then(function (list) { return list.filter(Boolean); });
  }
  root.querySelector(".clip").addEventListener("click", function () { fileIn.click(); });
  fileIn.addEventListener("change", function () {
    Array.prototype.forEach.call(fileIn.files || [], attach);
    fileIn.value = "";
  });
  // A screenshot copied to the clipboard is pasted straight into the chat.
  askIn.addEventListener("paste", function (e) {
    var files = e.clipboardData && e.clipboardData.files;
    if (!files || !files.length) return;
    e.preventDefault();
    Array.prototype.forEach.call(files, attach);
  });
  askGo.addEventListener("click", ask);
  askIn.addEventListener("keydown", function (e) {
    if (e.key === "Enter" && !e.isComposing) { e.preventDefault(); ask(); }
  });
  root.querySelector(".self").addEventListener("click", function () {
    chatEl.hidden = true;
    fhead.hidden = false;
    ftail.hidden = false;
    back.hidden = !ai.on;
    noteEl.focus();
  });
  // Back to the AI from the form (DV, 27 Nov 2026): the chat and whatever was typed in the
  // form stay as they were; the form shows under the chat only if it holds the AI's draft.
  function toChat() {
    chatEl.hidden = false;
    back.hidden = true;
    if (!fromDraft) {
      fhead.hidden = true;
      ftail.hidden = true;
    }
    askIn.focus();
  }
  back.addEventListener("click", toChat);
  wireMic(root.querySelector(".askmic"), askIn);
  wireMic(root.querySelector(".notemic"), noteEl);
  // Only a Next app's own route can have the assistant; it says whether it does.
  if (TICKETS) {
    assistCall({ messages: [] }).then(function (r) {
      if (r.status === 200 && r.data.on === true) { ai.on = true; startChat(); }
    });
  }

  pinbtn.addEventListener("click", function () {
    if (pointing) stopPointing();
    else startPointing();
  });

  cropbtn.addEventListener("click", function () {
    if (cropOverlay) stopCrop();
    else startCrop();
  });

  function renderPins() {
    pinsEl.innerHTML = "";
    pins.forEach(function (p, i) {
      var li = document.createElement("li");
      li.className = "pin";
      var img = p.region_shot ? "<img src='" + p.region_shot + "' alt=''>" : "";
      li.innerHTML =
        img +
        "<div class='pb'><code>" + p.selector + "</code>" +
        "<input placeholder='โน้ตจุดนี้…' value='" + (p.note || "").replace(/'/g, "&#39;") + "'></div>" +
        "<button class='x' title='remove'>✕</button>";
      var shot = li.querySelector("img");
      if (shot) shot.addEventListener("click", function () { openZoom(p.region_shot); });
      li.querySelector("input").addEventListener("input", function (e) { pins[i].note = e.target.value; });
      li.querySelector(".x").addEventListener("click", function () { pins.splice(i, 1); renderPins(); });
      pinsEl.appendChild(li);
    });
  }

  // --- point mode -------------------------------------------------------------

  function onMove(e) {
    var el = e.target;
    if (!el || host.contains(el) || el === hl) return;
    var r = el.getBoundingClientRect();
    hl.style.display = "block";
    hl.style.left = r.left + "px";
    hl.style.top = r.top + "px";
    hl.style.width = r.width + "px";
    hl.style.height = r.height + "px";
  }

  function onPick(e) {
    var el = e.target;
    if (!el || host.contains(el)) return; // clicks on our UI pass through
    e.preventDefault();
    e.stopPropagation();
    addPin({
      selector: cssPath(el),
      label: pinLabel(el, screenName(document)),
      note: "",
      box: pageBox(el),
      region_shot: "",
    }, captureElement(el));
    stopPointing();
    panel.hidden = false;
  }

  function startPointing() {
    stopCrop();
    pointing = true;
    pinbtn.classList.add("on");
    pinbtn.textContent = "📍 คลิก element ที่ต้องการ (Esc ยกเลิก)";
    panel.hidden = true;
    document.addEventListener("mousemove", onMove, true);
    document.addEventListener("click", onPick, true);
    document.addEventListener("keydown", onEsc, true);
  }

  function stopPointing() {
    pointing = false;
    pinbtn.classList.remove("on");
    pinbtn.textContent = "📍 ปักจุดบนหน้า";
    hl.style.display = "none";
    document.removeEventListener("mousemove", onMove, true);
    document.removeEventListener("click", onPick, true);
    document.removeEventListener("keydown", onEsc, true);
  }

  function onEsc(e) {
    if (e.key === "Escape") { stopPointing(); panel.hidden = false; }
  }

  // --- region crop (drag a rectangle to capture an area) ----------------------

  function startCrop() {
    stopPointing();
    cropbtn.classList.add("on");
    cropbtn.textContent = "◻ ลากคลุมพื้นที่ (Esc ยกเลิก)";
    panel.hidden = true;
    cropOverlay = document.createElement("div");
    cropOverlay.style.cssText =
      "position:fixed;inset:0;z-index:2147483646;cursor:crosshair;background:rgba(0,0,0,0.06)";
    cropRect = document.createElement("div");
    cropRect.style.cssText =
      "position:fixed;display:none;pointer-events:none;border:2px solid " +
      GREEN +
      ";background:rgba(88,204,2,0.12)";
    cropOverlay.appendChild(cropRect);
    document.documentElement.appendChild(cropOverlay);
    cropOverlay.addEventListener("mousedown", onCropDown);
    document.addEventListener("keydown", onCropEsc, true);
  }

  function stopCrop() {
    cropbtn.classList.remove("on");
    cropbtn.textContent = "◻ ลากครอปพื้นที่";
    document.removeEventListener("keydown", onCropEsc, true);
    document.removeEventListener("mousemove", onCropMove, true);
    document.removeEventListener("mouseup", onCropUp, true);
    if (cropOverlay) {
      cropOverlay.remove();
      cropOverlay = null;
      cropRect = null;
    }
    cropStart = null;
  }

  function onCropEsc(e) {
    if (e.key === "Escape") { stopCrop(); panel.hidden = false; }
  }

  function drawCropRect(e) {
    var x = Math.min(cropStart.x, e.clientX),
      y = Math.min(cropStart.y, e.clientY);
    var w = Math.abs(e.clientX - cropStart.x),
      h = Math.abs(e.clientY - cropStart.y);
    cropRect.style.left = x + "px";
    cropRect.style.top = y + "px";
    cropRect.style.width = w + "px";
    cropRect.style.height = h + "px";
  }

  function onCropDown(e) {
    e.preventDefault();
    cropStart = { x: e.clientX, y: e.clientY };
    cropRect.style.display = "block";
    drawCropRect(e);
    document.addEventListener("mousemove", onCropMove, true);
    document.addEventListener("mouseup", onCropUp, true);
  }

  function onCropMove(e) {
    if (cropStart) drawCropRect(e);
  }

  function onCropUp(e) {
    if (!cropStart) return;
    var x = Math.min(cropStart.x, e.clientX),
      y = Math.min(cropStart.y, e.clientY);
    var w = Math.abs(e.clientX - cropStart.x),
      h = Math.abs(e.clientY - cropStart.y);
    stopCrop();
    panel.hidden = false;
    if (w < 8 || h < 8) return; // ignore tiny drags
    addPin({
      selector: "region",
      label: regionLabel(w, h, screenName(document), regionWords(textsOnScreen(), { x: x, y: y, w: w, h: h })),
      note: "",
      box: {
        x: Math.round(x + window.scrollX),
        y: Math.round(y + window.scrollY),
        w: Math.round(w),
        h: Math.round(h),
      },
      region_shot: "",
    }, captureRegion(x, y, w, h));
  }

  // Capture a viewport rectangle by cloning <body> into an SVG foreignObject,
  // offset so the selected rect aligns to the image origin, then painting it to
  // PNG (svgToPNG). Cross-origin images won't render (CORS) but layout/text/colors
  // do — enough to point at a spot.
  function captureRegion(vx, vy, w, h) {
    try {
      w = Math.max(1, Math.round(w));
      h = Math.max(1, Math.round(h));
      var body = document.body;
      var clone = body.cloneNode(true);
      // Only rasterize images inside the crop rectangle (viewport coords), so a
      // small crop over an image-heavy page stays small instead of embedding
      // every full-res image on the page.
      // The body keeps its own margin: the copy sits at the page origin, so the
      // margin is what puts the content where the user saw it.
      inlineStyles(body, clone, { left: vx, top: vy, right: vx + w, bottom: vy + h });
      var html = new XMLSerializer().serializeToString(clone);
      var fw = Math.max(body.scrollWidth, window.innerWidth);
      var fh = Math.max(body.scrollHeight, window.innerHeight);
      var ox = -(vx + window.scrollX),
        oy = -(vy + window.scrollY);
      var svg =
        "<svg xmlns='http://www.w3.org/2000/svg' width='" + w + "' height='" + h + "'>" +
        "<foreignObject x='" + ox + "' y='" + oy + "' width='" + fw + "' height='" + fh + "'>" +
        "<div xmlns='http://www.w3.org/1999/xhtml'>" + html + "</div>" +
        "</foreignObject></svg>";
      return svgToPNG("data:image/svg+xml;charset=utf-8," + encodeURIComponent(svg), w, h);
    } catch (e) {
      return Promise.resolve("");
    }
  }

  // --- DV's limits -------------------------------------------------------------
  // DV's relay and Gateway take a report only within these (DV, 24 Nov 2026): the
  // note at most 4,000 characters, at most 20 pins, each pin's note at most 1,000,
  // counted as JavaScript counts a string's length. The widget checks the report
  // before sending and says in Thai what is too long and by how much: a customer
  // who went over used to see only "HTTP 422".
  var NOTE_MAX = 4000;
  var PINS_MAX = 20;
  var PIN_NOTE_MAX = 1000;
  function num(n) { return n.toLocaleString("en-US"); }
  // overLimits says, in Thai, each way a report of note and pins is over the limits;
  // noteName is what the note's field is called on the panel.
  function overLimits(note, pins, noteName) {
    var over = [];
    if (note.length > NOTE_MAX) {
      over.push("ช่อง \"" + noteName + "\" ยาว " + num(note.length) + " ตัวอักษร เกินมา " + num(note.length - NOTE_MAX) +
        " (ได้ไม่เกิน " + num(NOTE_MAX) + ")");
    }
    if (pins.length > PINS_MAX) {
      over.push("มี " + num(pins.length) + " จุด เกินมา " + num(pins.length - PINS_MAX) + " จุด (ได้ไม่เกิน " + PINS_MAX +
        " จุด นับรวมรูปที่แนบในแชต)");
    }
    pins.forEach(function (p, i) {
      var n = (p.note || "").length;
      if (n > PIN_NOTE_MAX) {
        over.push("โน้ตของจุดที่ " + (i + 1) + " ยาว " + num(n) + " ตัวอักษร เกินมา " + num(n - PIN_NOTE_MAX) +
          " (ได้จุดละไม่เกิน " + num(PIN_NOTE_MAX) + ")");
      }
    });
    return over;
  }
  // refusal is what to tell the customer when the receiver turned the report away:
  // the fields DV named, in Thai, for a 422; otherwise the status.
  function refusal(status, text) {
    var v = null;
    try { v = JSON.parse(text); } catch (e) { v = null; }
    if (status !== 422 || !v || v.error !== "invalid_payload" || !Array.isArray(v.issues) || !v.issues.length) {
      return "HTTP " + status;
    }
    return "ระบบปลายทางไม่รับ: " + v.issues.map(function (s) {
      var path = Array.isArray(s && s.path) ? s.path.join(".") : String((s && s.path) || "");
      var pin = /^payload\.pins\.(\d+)\.note$/.exec(path);
      var big = s && s.code === "too_big";
      if (path === "note") return "ช่อง \"สิ่งที่อยากให้แก้\"" + (big ? " ยาวเกิน (ได้ไม่เกิน " + num(NOTE_MAX) + " ตัวอักษร)" : " ไม่ถูกต้อง");
      if (pin) return "โน้ตของจุดที่ " + (Number(pin[1]) + 1) + (big ? " ยาวเกิน (ได้จุดละไม่เกิน " + num(PIN_NOTE_MAX) + " ตัวอักษร)" : " ไม่ถูกต้อง");
      if (path === "payload.pins") return big ? "จุดมากเกิน (ได้ไม่เกิน " + PINS_MAX + " จุด)" : "จุดที่ปักไม่ถูกต้อง";
      return "ช่อง " + path + (big ? " ยาวเกิน" : " ไม่ถูกต้อง");
    }).join(" · ");
  }
  // --- end of DV's limits -------------------------------------------------------

  // --- submit -----------------------------------------------------------------

  sendBtn.addEventListener("click", function () {
    var note = noteWithScreen((noteEl.value || "").trim(), screenName(document), pins.length);
    if (!note && pins.length === 0) {
      setStatus("เพิ่มโน้ตหรือปักจุดก่อนนะ", "err");
      return;
    }
    // A business owner's short note with nothing pinned ("เปลี่ยนเป็น กว้าง xยาว", NTC
    // build 9) left the builder guessing where: the widget asks once, and a second
    // press sends it as it is. A draft from the 💬 assistant has been asked about.
    if (!nudged && !fromDraft && pins.length === 0 && ai.files.length === 0 && (noteEl.value || "").trim().length < 40) {
      nudged = true;
      setStatus("ช่วยบอกด้วยว่าตรงไหน กด 📍 ชี้จุดที่อยากให้แก้ ทีมจะได้แก้ถูกที่ ถ้าจะส่งเลย กดส่งอีกครั้งครับ", "");
      return;
    }
    sendBtn.disabled = true;
    setStatus("กำลังส่ง…", "");
    Promise.all(shots)
      .then(pinsFromChat)
      .then(function (fromChat) {
        // The note is what the customer wrote; each pin's note stays in its pin.
        var all = pins.concat(fromChat);
        var over = overLimits(note, all, noteLbl.textContent);
        if (over.length) {
          setStatus("ยังไม่ได้ส่ง — " + over.join(" · "), "err");
          return null;
        }
        var body = {
          project_id: PROJECT,
          category: category,
          priority: priority,
          note: note,
          page_url: location.href,
          reporter: "",
          payload: {
            pins: all,
            full_shot: "",
            viewport: { w: window.innerWidth, h: window.innerHeight },
            user_agent: navigator.userAgent,
          },
        };
        return fetch(INGEST, {
          method: "POST",
          headers: jsonHeaders(INGEST),
          body: JSON.stringify(body),
        });
      })
      .then(function (res) {
        if (!res) return; // over the limits: said so, nothing sent
        if (!res.ok) {
          return res.text().catch(function () { return ""; }).then(function (text) {
            throw new Error(refusal(res.status, text));
          });
        }
        pins = []; shots = []; renderPins(); noteEl.value = ""; nudged = false; fromDraft = false;
        if (ai.on) startChat();
        if (TICKETS) {
          // The ticket waits in the company's fittcore until it is sent from 📋,
          // unless the app forwards every ticket by itself.
          setStatus(mode() === "auto" ? "บันทึกแล้ว ✓ ระบบส่งต่อให้ DV เอง" : "บันทึกแล้ว ✓ กด 📋 เพื่อเลือกส่งไปฐานกลาง", "ok");
          if (tk.view === "ready") loadTickets(true);
          setTimeout(function () { panel.hidden = true; setStatus("", ""); }, 2600);
          return;
        }
        setStatus("ส่งแล้ว ขอบคุณ! ✓", "ok");
        setTimeout(function () { panel.hidden = true; setStatus("", ""); }, 1400);
      })
      .catch(function (err) {
        setStatus("ส่งไม่สำเร็จ — " + err.message, "err");
      })
      .finally(function () { sendBtn.disabled = false; });
  });

  function setStatus(msg, kind) {
    statusEl.textContent = msg;
    statusEl.className = "status" + (kind ? " " + kind : "");
  }
})();
