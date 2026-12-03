// Enhancement over the server HTML: theme, shortcuts, command line.
// Without this file the site works through links and the search form.
(function () {
  "use strict";

  var root = document.documentElement;
  var sections = { projects: "/projects/", news: "/news/", archive: "/archive/", files: "/files/", whoami: "/whoami/" };
  var keys = { "1": "projects", "2": "news", "3": "archive", "4": "files", "5": "whoami" };
  var help = "ls · cd <раздел> · cat <проект> · grep <текст> · theme [dark|light] · help · клавиши 1–5, /, Cmd/Ctrl+K";

  var status = document.getElementById("status");
  var idle = status ? status.textContent : "";
  var timer;

  function say(text) {
    if (!status) return;
    status.textContent = text;
    clearTimeout(timer);
    timer = setTimeout(function () { status.textContent = idle; }, 8000);
  }

  function theme() { return root.getAttribute("data-theme") === "dark" ? "dark" : "light"; }

  var btn = document.getElementById("theme");
  function label() {
    if (!btn) return;
    var next = theme() === "dark" ? "light" : "dark";
    btn.textContent = "[ " + next + " ]";
    btn.setAttribute("aria-label", "Включить " + (next === "dark" ? "тёмную" : "светлую") + " тему");
  }
  function setTheme(t) {
    root.setAttribute("data-theme", t);
    try { localStorage.setItem("theme", t); } catch (e) {}
    label();
  }
  if (btn) {
    btn.hidden = false;
    label();
    btn.addEventListener("click", function () { setTheme(theme() === "dark" ? "light" : "dark"); });
  }

  function go(path) { window.location.assign(path); }

  function cd(arg) {
    if (!arg || arg === "~" || arg === "/" || arg === "~/") return go("/");
    var p = arg.replace(/^~?\/+/, "").replace(/\/+$/, "");
    if (p === "..") {
      var up = location.pathname.replace(/[^/]+\/$/, "");
      return go(up || "/");
    }
    var parts = p.split("/");
    if (!sections[parts[0]]) return say("cd: " + arg + ": нет такого раздела — " + Object.keys(sections).join(" "));
    go("/" + parts.map(encodeURIComponent).join("/") + "/");
  }

  var form = document.getElementById("cmdform");
  var input = document.getElementById("cmd");
  var projects = form ? (form.getAttribute("data-projects") || "").split(" ").filter(Boolean) : [];

  function run(line) {
    var words = line.trim().split(/\s+/);
    var cmd = words[0], arg = words.slice(1).join(" ");
    switch (cmd) {
      case "":
        return;
      case "ls":
        if (arg) return cd(arg);
        return say(Object.keys(sections).map(function (s) { return s + "/"; }).join("  "));
      case "cd":
        return cd(arg);
      case "cat":
        if (!arg) return say("cat: укажите проект — " + projects.join(" "));
        if (projects.indexOf(arg) < 0) return say("cat: " + arg + ": нет такого проекта — " + projects.join(" "));
        return go("/projects/" + encodeURIComponent(arg) + "/");
      case "grep":
        if (!arg) return say("grep: укажите текст");
        return go("/search?q=" + encodeURIComponent(arg));
      case "theme":
        if (arg && arg !== "dark" && arg !== "light") return say("theme: dark или light");
        setTheme(arg || (theme() === "dark" ? "light" : "dark"));
        return say("theme: " + theme());
      case "help":
        return say(help);
      case "sudo":
        return go("/admin/");
      default:
        return say(cmd + ": команда не найдена — help");
    }
  }

  if (form && input) {
    form.addEventListener("submit", function (e) {
      e.preventDefault();
      var line = input.value;
      input.value = "";
      run(line);
    });
    input.addEventListener("keydown", function (e) {
      if (e.key === "Escape") input.blur();
    });
  }

  function typing(el) {
    if (!el) return false;
    var tag = el.tagName;
    return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || el.isContentEditable;
  }

  // Cmd/Ctrl+K: quick search in a <dialog> over the page; data from /search.json.
  var qs = document.getElementById("qs");
  var qsInput = document.getElementById("qs-q");
  var qsList = document.getElementById("qs-list");
  var qsN = document.getElementById("qs-n");
  var qsAll = document.getElementById("qs-all");
  var mac = /Mac|iPhone|iPad|iPod/.test(navigator.platform || navigator.userAgent);
  var groups = [["project", "projects/"], ["news", "news.log"], ["post", "archive/"]];
  var qsOpts = [], qsActive = -1, qsTimer, qsAbort, qsSeq = 0, qsReturn = null, qsRecent = null;

  function plural(n, one, few, many) {
    var m10 = n % 10, m100 = n % 100;
    if (m10 === 1 && m100 !== 11) return one;
    if (m10 >= 2 && m10 <= 4 && (m100 < 10 || m100 >= 20)) return few;
    return many;
  }

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text) e.textContent = text;
    return e;
  }

  function setActive(i, scroll) {
    if (qsActive >= 0 && qsOpts[qsActive]) qsOpts[qsActive].setAttribute("aria-selected", "false");
    qsActive = i;
    if (i < 0 || !qsOpts[i]) {
      qsInput.removeAttribute("aria-activedescendant");
      return;
    }
    qsOpts[i].setAttribute("aria-selected", "true");
    qsInput.setAttribute("aria-activedescendant", qsOpts[i].id);
    if (scroll) qsOpts[i].scrollIntoView({ block: "nearest" });
  }

  // Title and snippet arrive HTML-escaped from the server; the only markup in them is <mark>.
  function show(res) {
    qsList.textContent = "";
    qsOpts = [];
    qsActive = -1;
    var n = 0;
    groups.forEach(function (g) {
      var items = res.items.filter(function (it) { return it.kind === g[0]; });
      if (!items.length) return;
      var box = el("div", "qs-group");
      box.setAttribute("role", "group");
      var h = el("h2", "", "$ ls " + g[1]);
      h.id = "qs-g-" + g[0];
      box.setAttribute("aria-labelledby", h.id);
      box.appendChild(h);
      items.forEach(function (it) {
        var a = el("a", "qs-opt");
        a.href = it.url;
        a.id = "qs-o-" + n++;
        a.tabIndex = -1;
        a.setAttribute("role", "option");
        a.setAttribute("aria-selected", "false");
        var path = el("span", "qs-path", it.path);
        if (it.date) path.appendChild(el("span", "dim", "  " + it.date));
        a.appendChild(path);
        var t = el("span", "qs-title");
        t.innerHTML = it.title;
        a.appendChild(t);
        if (it.snippet) {
          var sn = el("span", "qs-snip");
          sn.innerHTML = it.snippet;
          a.appendChild(sn);
        }
        a.addEventListener("mousemove", function () { if (qsOpts[qsActive] !== a) setActive(qsOpts.indexOf(a), false); });
        box.appendChild(a);
        qsOpts.push(a);
      });
      qsList.appendChild(box);
    });
    if (!qsOpts.length) qsList.appendChild(el("p", "qs-empty", res.q ? "grep: " + res.q + ": ничего не найдено" : "пока пусто"));
    if (res.recent) qsN.textContent = "последние новости и проекты";
    else qsN.textContent = res.total + " " + plural(res.total, "совпадение", "совпадения", "совпадений") +
      (res.total > qsOpts.length ? ", показано " + qsOpts.length : "");
    qsAll.href = res.all || "/search";
    qsAll.hidden = !res.all;
    setActive(qsOpts.length ? 0 : -1, true);
  }

  function query() {
    var q = qsInput.value.trim();
    if (!q && qsRecent) return show(qsRecent);
    if (qsAbort) qsAbort.abort();
    qsAbort = typeof AbortController === "function" ? new AbortController() : null;
    var seq = ++qsSeq;
    fetch("/search.json?limit=10&q=" + encodeURIComponent(q), { signal: qsAbort ? qsAbort.signal : undefined, headers: { Accept: "application/json" } })
      .then(function (r) { if (!r.ok) throw new Error("HTTP " + r.status); return r.json(); })
      .then(function (res) {
        if (seq !== qsSeq) return;
        if (!q) qsRecent = res;
        show(res);
      })
      .catch(function (err) {
        if (err.name === "AbortError" || seq !== qsSeq) return;
        qsN.textContent = "grep: ошибка запроса — Enter откроет /search";
      });
  }

  function openQuick() {
    if (!qs || typeof qs.showModal !== "function") return go("/search");
    if (qs.open) { qsInput.select(); return; }
    qsReturn = document.activeElement;
    qs.showModal();
    qsInput.focus();
    qsInput.select();
    query();
  }

  function openOpt(i, newTab) {
    var a = qsOpts[i];
    if (!a) return;
    if (newTab) window.open(a.href, "_blank", "noopener");
    else go(a.href);
  }

  if (qs && qsInput) {
    var qk = document.getElementById("qk");
    var mod = mac ? "⌘" : "Ctrl+";
    document.getElementById("qk-key").textContent = mod + "K";
    document.getElementById("qs-mod").textContent = mod;
    if (qk) {
      qk.title = "Поиск (" + mod + "K)";
      qk.addEventListener("click", function (e) {
        if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        openQuick();
      });
    }
    qsInput.addEventListener("input", function () {
      // Пока ответа нет, старый список не к этому запросу: Enter отправит форму на /search.
      setActive(-1, false);
      clearTimeout(qsTimer);
      qsTimer = setTimeout(query, 150);
    });
    qsInput.addEventListener("keydown", function (e) {
      if (e.isComposing) return;
      var n = qsOpts.length;
      if (e.key === "ArrowDown" && n) {
        e.preventDefault();
        setActive((qsActive + 1) % n, true);
      } else if (e.key === "ArrowUp" && n) {
        e.preventDefault();
        setActive((qsActive - 1 + n) % n, true);
      } else if (e.key === "Enter") {
        // Без выбранного результата Enter отправляет форму на /search.
        if (qsActive < 0) return;
        e.preventDefault();
        openOpt(qsActive, e.metaKey || e.ctrlKey);
      }
    });
    // Клик по фону (вне содержимого диалога) закрывает.
    qs.addEventListener("click", function (e) {
      if (e.target !== qs) return;
      var r = qs.getBoundingClientRect();
      if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) qs.close();
    });
    qs.addEventListener("close", function () {
      clearTimeout(qsTimer);
      if (qsAbort) qsAbort.abort();
      if (qsReturn && typeof qsReturn.focus === "function" && document.contains(qsReturn)) qsReturn.focus();
      qsReturn = null;
    });
    // Назад в браузере возвращает страницу из bfcache с открытым диалогом — закрываем.
    window.addEventListener("pageshow", function (e) { if (e.persisted && qs.open) qs.close(); });
  }

  // Cmd/Ctrl+K: в своих полях поиска — открыть диалог; в чужих полях ввода и редакторах сочетание
  // не трогаем (там оно может быть занято, например «вставить ссылку»).
  function quickKey(e) {
    if (!(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return false;
    if (e.code !== "KeyK" && (e.key || "").toLowerCase() !== "k") return false;
    var t = e.target;
    return !typing(t) || t === input || t === qsInput || (t.form && t.form.getAttribute("role") === "search");
  }

  // Сокращённая sha256 (data-copy): клик или Enter копирует полное значение. Без скрипта
  // (или без Clipboard API вне https) оно остаётся в title.
  if (navigator.clipboard) {
    Array.prototype.forEach.call(document.querySelectorAll("[data-copy]"), function (el) {
      var text = el.textContent;
      var back;
      el.setAttribute("role", "button");
      el.setAttribute("tabindex", "0");
      el.setAttribute("aria-label", "Скопировать " + el.getAttribute("data-copy"));
      function copy() {
        navigator.clipboard.writeText(el.getAttribute("data-copy")).then(function () {
          el.textContent = "скопировано";
          el.classList.add("copied");
          say("sha256 скопирована");
          clearTimeout(back);
          back = setTimeout(function () { el.textContent = text; el.classList.remove("copied"); }, 1500);
        }, function () { say("не удалось скопировать — значение в подсказке"); });
      }
      el.addEventListener("click", copy);
      el.addEventListener("keydown", function (e) {
        if (e.key !== "Enter" && e.key !== " ") return;
        e.preventDefault();
        copy();
      });
    });
  }

  document.addEventListener("keydown", function (e) {
    if (e.defaultPrevented) return;
    if (qs && quickKey(e)) {
      e.preventDefault();
      openQuick();
      return;
    }
    if (qs && qs.open) return;
    if (e.ctrlKey || e.metaKey || e.altKey || typing(e.target)) return;
    if (e.key === "/" && input) {
      e.preventDefault();
      input.focus();
      return;
    }
    var s = keys[e.key];
    if (s) go(sections[s]);
  });
})();
