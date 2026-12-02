/* Messages Enhanced: the message box is a contenteditable <div>, because
 * Chrome on Android only hands keyboard images, stickers and GIFs (Gboard's
 * commitContent) to contenteditable elements, not to <textarea>.
 *
 * TMTextbox(el) gives the div the parts of the textarea API app.js uses:
 * .value, .placeholder, .selectionStart / .selectionEnd (kept while
 * blurred, like a textarea), .setSelectionRange() and a .focus() that
 * restores the caret. The content is plain text, <br> line breaks, and
 * atomic mention chips. A chip shows "@Name" and serializes as the same
 * no-break-space token the wire format uses ("\u00A0@Name\u00A0", or
 * "@Name\u00A0" when the token had no leading no-break space). The caret
 * cannot sit inside a chip. Anything else (pasted or dropped HTML, keyboard
 * <div>s) is flattened after each edit, outside IME composition. Images that
 * still land in the box as <img> (blob:/data:) are handed to onImage as files. */
(function () {
  "use strict";
  var BLOCK = { DIV: 1, P: 1, LI: 1, UL: 1, OL: 1, BLOCKQUOTE: 1, PRE: 1, H1: 1, H2: 1, H3: 1, H4: 1, H5: 1, H6: 1 };
  var MENTION_TOKEN = /(^|\u00A0)@([^\u00A0\n@]{1,60})\u00A0/g;

  function isChip(node) {
    return !!(node && node.nodeType === 1 && node.classList && node.classList.contains("mention-chip"));
  }
  function chipName(node) {
    var n = node.getAttribute("data-mention");
    if (n) return n;
    var t = node.textContent || "";
    return t.charAt(0) === "@" ? t.slice(1) : t;
  }
  function chipSerial(node) {
    var lead = node.getAttribute("data-lead") === "0" ? "" : "\u00A0";
    return lead + "@" + chipName(node) + "\u00A0";
  }
  function makeChip(name, lead) {
    var s = document.createElement("span");
    s.className = "mention-chip";
    s.setAttribute("contenteditable", "false");
    s.setAttribute("spellcheck", "false");
    s.setAttribute("data-mention", name);
    if (!lead) s.setAttribute("data-lead", "0");
    s.textContent = "@" + name;
    return s;
  }
  function appendParsed(parent, text) {
    var re = new RegExp(MENTION_TOKEN.source, "g"), last = 0, m;
    while ((m = re.exec(text))) {
      if (m.index > last) parent.appendChild(document.createTextNode(text.slice(last, m.index)));
      parent.appendChild(makeChip(m[2], m[1] === "\u00A0"));
      last = m.index + m[0].length;
    }
    if (last < text.length) parent.appendChild(document.createTextNode(text.slice(last)));
  }
  function nodeLen(node) {
    if (!node) return 0;
    if (node.nodeType === 3) return node.data.length;
    if (isChip(node)) return chipSerial(node).length;
    if (node.nodeName === "BR") return 1;
    return 1;
  }

  // Text of a node tree: text as is, <br> = "\n", mention chips as their
  // no-break-space token, block elements on their own lines.
  function textOf(root, strip) {
    var out = "", brk = false;
    function walk(node) {
      for (var c = node.firstChild; c; c = c.nextSibling) {
        if (c.nodeType === 3) {
          if (c.data) { if (brk) { out += "\n"; brk = false; } out += c.data; }
        } else if (c.nodeType === 1) {
          if (isChip(c)) {
            if (brk) { out += "\n"; brk = false; }
            out += chipSerial(c);
          } else if (c.nodeName === "BR") { if (brk) { out += "\n"; brk = false; } out += "\n"; }
          else if (BLOCK[c.nodeName]) {
            if (out !== "" && (brk || out.charAt(out.length - 1) !== "\n")) out += "\n";
            brk = false;
            var before = out.length;
            walk(c);
            // A block ending in <br> (e.g. <div><br></div>): that <br> only gives the empty line its height.
            if (c.lastChild && c.lastChild.nodeName === "BR" && out.length > before && out.charAt(out.length - 1) === "\n") out = out.slice(0, -1);
            brk = true;
          } else if (c.nodeName !== "IMG" && c.nodeName !== "STYLE" && c.nodeName !== "SCRIPT") walk(c);
        }
      }
    }
    walk(root);
    // A trailing <br> in the box only makes a final empty line visible.
    // So does a "\n" ending the last text node (Chrome writes "a\n\n" for
    // Shift+Enter at the end with white-space: pre-wrap).
    var last = root.lastChild;
    if (strip && last && out.charAt(out.length - 1) === "\n" && (last.nodeName === "BR" || (last.nodeType === 3 && /\n$/.test(last.data)))) out = out.slice(0, -1);
    return out;
  }
  function isFlat(el) {
    for (var c = el.firstChild; c; c = c.nextSibling) {
      if (c.nodeType === 1 && c.nodeName !== "BR" && !isChip(c)) return false;
      if (c.nodeType === 3 && c.data.indexOf("\n") >= 0) return false;
      if (c.nodeType !== 1 && c.nodeType !== 3) return false;
    }
    return true;
  }
  function hasRawMention(el) {
    var re = new RegExp(MENTION_TOKEN.source);
    for (var c = el.firstChild; c; c = c.nextSibling) {
      if (c.nodeType === 3 && re.test(c.data)) return true;
    }
    return false;
  }

  window.TMTextbox = function (el, opts) {
    opts = opts || {};
    var saved = { start: 0, end: 0 }, composing = false, snapping = false, lastCaret = 0;

    function inside(node) { return node && (node === el || el.contains(node)); }
    function chipAncestor(node) {
      for (var n = node; n && n !== el; n = n.parentNode) if (isChip(n)) return n;
      return null;
    }
    function offsetBefore(node) {
      var pos = 0;
      for (var c = el.firstChild; c && c !== node; c = c.nextSibling) pos += nodeLen(c);
      return pos;
    }
    // Offset (in .value characters) of a DOM point inside el.
    // A point inside a mention chip is the chip's end: the caret cannot land in it.
    function offsetOf(node, off) {
      var chip = chipAncestor(node);
      if (chip) return offsetBefore(chip) + nodeLen(chip);
      if (node === el) {
        var pos = 0, i;
        for (i = 0; i < off && i < el.childNodes.length; i++) pos += nodeLen(el.childNodes[i]);
        return pos;
      }
      var r = document.createRange();
      r.setStart(el, 0);
      try { r.setEnd(node, off); } catch (e) { return getValue().length; }
      var d = document.createElement("div");
      d.appendChild(r.cloneContents());
      return textOf(d, false).length;
    }
    function liveSel() {
      var s = window.getSelection && window.getSelection();
      if (!s || !s.rangeCount || !inside(s.anchorNode) || !inside(s.focusNode)) return null;
      var r = s.getRangeAt(0);
      var a = offsetOf(r.startContainer, r.startOffset), b = offsetOf(r.endContainer, r.endOffset);
      var n = getValue().length;
      if (a > b) { var t = a; a = b; b = t; }
      return { start: Math.min(a, n), end: Math.min(b, n) };
    }
    function getValue() { return textOf(el, true); }
    function setValue(v) {
      v = v == null ? "" : String(v).replace(/\r\n?/g, "\n");
      while (el.firstChild) el.removeChild(el.firstChild);
      var parts = v.split("\n");
      parts.forEach(function (p, i) {
        if (i) el.appendChild(document.createElement("br"));
        if (p) appendParsed(el, p);
      });
      if (v.charAt(v.length - 1) === "\n") el.appendChild(document.createElement("br"));
      var n = v.length;
      saved = { start: Math.min(saved.start, n), end: Math.min(saved.end, n) };
      sync();
    }
    // DOM point for a .value offset. Mention chips are atomic: an offset
    // inside a chip's token lands after the chip.
    function pointAt(i) {
      var pos = 0, idx = 0;
      for (var c = el.firstChild; c; c = c.nextSibling, idx++) {
        var len = nodeLen(c);
        if (isChip(c)) {
          if (i <= pos) return { node: el, off: idx };
          if (i <= pos + len) return { node: el, off: idx + 1 };
        } else if (c.nodeType === 3) {
          if (i <= pos + len) return { node: c, off: i - pos };
        } else if (i <= pos) return { node: el, off: idx };
        pos += len;
      }
      return { node: el, off: el.childNodes.length };
    }
    function setSel(a, b) {
      if (!isFlat(el) || hasRawMention(el)) normalize(true);
      var n = getValue().length;
      a = Math.max(0, Math.min(a | 0, n)); b = Math.max(a, Math.min(b == null ? a : b | 0, n));
      saved = { start: a, end: b };
      lastCaret = b;
      if (document.activeElement !== el) return;
      var s = window.getSelection(), r = document.createRange(), p = pointAt(a), q = pointAt(b);
      r.setStart(p.node, p.off); r.setEnd(q.node, q.off);
      s.removeAllRanges(); s.addRange(r);
    }
    function sync() { el.classList.toggle("empty", !el.firstChild || getValue() === ""); }
    // Flatten anything that isn't text, <br>, or a mention chip, and turn a
    // pasted "\u00A0@Name\u00A0" run into a chip. Keeps the caret.
    function normalize(force) {
      if (composing && !force) return;
      var imgs = el.querySelectorAll("img");
      if (imgs.length && opts.onImage) {
        Array.prototype.forEach.call(imgs, function (im) {
          var src = im.getAttribute("src") || "";
          if (/^(blob:|data:image\/)/.test(src)) opts.onImage(src);
        });
      }
      if (isFlat(el) && !hasRawMention(el)) { sync(); return; }
      var sel = document.activeElement === el ? liveSel() : null;
      setValue(getValue());
      if (sel) setSel(sel.start, sel.end);
    }
    // Arrow keys and clicks can land inside a chip. Step out to the side the
    // caret came from, so Left from after the chip goes before it.
    function snapOutOfChip() {
      if (snapping || composing || document.activeElement !== el) return;
      var s = window.getSelection();
      if (!s || !s.rangeCount || !s.isCollapsed) return;
      var r = s.getRangeAt(0);
      var chip = chipAncestor(r.startContainer);
      if (!chip) {
        var live = liveSel();
        if (live) lastCaret = live.end;
        return;
      }
      var before = offsetBefore(chip), after = before + nodeLen(chip);
      var dest = lastCaret <= before ? after : before;
      snapping = true;
      setSel(dest, dest);
      snapping = false;
    }
    function writeClipboard(e) {
      var s = liveSel();
      if (!s || s.start === s.end || !e.clipboardData) return null;
      var v = getValue();
      e.preventDefault();
      e.clipboardData.setData("text/plain", v.slice(s.start, s.end));
      return s;
    }

    Object.defineProperty(el, "value", { configurable: true, get: getValue, set: setValue });
    Object.defineProperty(el, "placeholder", {
      configurable: true,
      get: function () { return el.getAttribute("data-placeholder") || ""; },
      set: function (v) { el.setAttribute("data-placeholder", v == null ? "" : String(v)); },
    });
    Object.defineProperty(el, "selectionStart", { configurable: true, get: function () { var s = liveSel(); if (s) saved = s; return saved.start; } });
    Object.defineProperty(el, "selectionEnd", { configurable: true, get: function () { var s = liveSel(); if (s) saved = s; return saved.end; } });
    el.setSelectionRange = function (a, b) { setSel(a, b); };
    var nativeFocus = HTMLElement.prototype.focus;
    el.focus = function (o) {
      var was = document.activeElement === el;
      nativeFocus.call(el, o);
      if (!was) setSel(saved.start, saved.end);
    };

    document.addEventListener("selectionchange", function () {
      if (document.activeElement !== el) return;
      snapOutOfChip();
      var s = liveSel();
      if (s) saved = s;
    });
    // A key can arrive before selectionchange. Step out before the edit so
    // the character is not typed into the chip.
    el.addEventListener("keydown", function () { snapOutOfChip(); }, true);
    el.addEventListener("beforeinput", function () { snapOutOfChip(); }, true);
    el.addEventListener("mousedown", function (e) {
      var chip = e.target && e.target.closest ? e.target.closest(".mention-chip") : null;
      if (!chip || !el.contains(chip)) return;
      e.preventDefault();
      var rect = chip.getBoundingClientRect();
      var before = offsetBefore(chip);
      var dest = e.clientX <= rect.left + rect.width / 2 ? before : before + nodeLen(chip);
      el.focus();
      setSel(dest, dest);
    });
    el.addEventListener("copy", writeClipboard);
    el.addEventListener("cut", function (e) {
      var s = writeClipboard(e);
      if (!s) return;
      var v = getValue();
      setValue(v.slice(0, s.start) + v.slice(s.end));
      setSel(s.start, s.start);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
    el.addEventListener("compositionstart", function () { composing = true; });
    el.addEventListener("compositionend", function () { composing = false; setTimeout(function () { normalize(false); }, 0); });
    // Capture phase: runs before app.js's input listeners read .value.
    el.addEventListener("input", function () { normalize(false); }, true);
    sync();
    return el;
  };
  window.TMTextbox.textOf = textOf;
})();
