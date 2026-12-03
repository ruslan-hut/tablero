// Google Analytics 4 behind the consent banner, Consent Mode v2. Every signal is denied by default and
// the advertising ones stay denied; gtag.js is fetched only after "Accept", so a visitor who declines
// or ignores the banner sends nothing to Google.
(function () {
  "use strict";
  var me = document.currentScript, id = me && me.getAttribute("data-id");
  if (!id) return;
  var KEY = "consent", loaded = false;

  window.dataLayer = window.dataLayer || [];
  function gtag() { window.dataLayer.push(arguments); }
  gtag("consent", "default", {
    analytics_storage: "denied", ad_storage: "denied", ad_user_data: "denied", ad_personalization: "denied"
  });
  gtag("set", "ads_data_redaction", true);

  function stored() { try { return localStorage.getItem(KEY); } catch (e) { return null; } }
  function store(v) { try { localStorage.setItem(KEY, v); } catch (e) {} }

  function load() {
    if (loaded) return;
    loaded = true;
    gtag("js", new Date());
    gtag("config", id, { allow_google_signals: false, allow_ad_personalization_signals: false });
    var s = document.createElement("script");
    s.async = true;
    s.src = "https://www.googletagmanager.com/gtag/js?id=" + encodeURIComponent(id);
    document.head.appendChild(s);
  }

  // dropCookies removes _ga and _ga_* on this host and every parent domain GA may have used.
  function dropCookies() {
    var parts = location.hostname.split("."), domains = [""];
    for (var i = 0; i < parts.length - 1; i++) domains.push("; domain=." + parts.slice(i).join("."));
    document.cookie.split(";").forEach(function (c) {
      var name = c.split("=")[0].trim();
      if (name !== "_ga" && name.indexOf("_ga_") !== 0) return;
      domains.forEach(function (d) {
        document.cookie = name + "=; expires=Thu, 01 Jan 1970 00:00:00 GMT; path=/" + d;
      });
    });
  }

  function apply(v) {
    if (v === "granted") {
      window["ga-disable-" + id] = false;
      gtag("consent", "update", { analytics_storage: "granted" });
      load();
    } else if (v === "denied") {
      window["ga-disable-" + id] = true;
      gtag("consent", "update", { analytics_storage: "denied" });
      dropCookies();
    }
  }

  var choice = stored();
  apply(choice);

  var box = document.getElementById("consent");
  if (!box) return;
  function show() {
    box.hidden = false;
    var b = box.querySelector("button");
    if (b) b.focus();
  }
  box.addEventListener("click", function (e) {
    var b = e.target.closest("button[data-consent]");
    if (!b) return;
    var v = b.getAttribute("data-consent");
    store(v);
    apply(v);
    box.hidden = true;
  });
  var open = document.getElementById("consent-open");
  if (open) open.addEventListener("click", function (e) {
    e.preventDefault();
    show();
  });
  if (choice !== "granted" && choice !== "denied") box.hidden = false;
})();
