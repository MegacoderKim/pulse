/* Pulse browser helper (embedded at /_pulse/assets/pulse.js)
 * - Persistent Light / Dark mode toggle synced to html[data-theme]
 * - Standard HTMX 401/403/422 fragment swap handling
 */
(function () {
  var STORAGE_KEY = "pulse-theme";

  function preferredTheme() {
    try {
      var saved = localStorage.getItem(STORAGE_KEY);
      if (saved === "light" || saved === "dark") return saved;
    } catch (_) {}
    if (window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches) {
      return "dark";
    }
    return "light";
  }

  function applyTheme(theme) {
    document.documentElement.setAttribute("data-theme", theme);
    var buttons = document.querySelectorAll("[data-pulse-theme-toggle]");
    buttons.forEach(function (btn) {
      var next = theme === "dark" ? "light" : "dark";
      btn.setAttribute("aria-pressed", theme === "dark" ? "true" : "false");
      btn.setAttribute("title", "Switch to " + next + " mode");
      btn.textContent = theme === "dark" ? "☀ Light" : "☾ Dark";
    });
  }

  function toggleTheme() {
    var current = document.documentElement.getAttribute("data-theme") === "dark" ? "dark" : "light";
    var next = current === "dark" ? "light" : "dark";
    try {
      localStorage.setItem(STORAGE_KEY, next);
    } catch (_) {}
    applyTheme(next);
  }

  // Apply saved theme immediately to avoid flash on page load.
  applyTheme(preferredTheme());

  document.addEventListener("DOMContentLoaded", function () {
    applyTheme(preferredTheme());
    document.querySelectorAll("[data-pulse-theme-toggle]").forEach(function (btn) {
      btn.addEventListener("click", toggleTheme);
    });
  });

  // Allow HTMX to swap 401/403/422 validation and RBAC toast fragments cleanly.
  document.addEventListener("htmx:beforeSwap", function (evt) {
    var s = evt.detail && evt.detail.xhr ? evt.detail.xhr.status : 0;
    if (s === 401 || s === 403 || s === 422) {
      evt.detail.shouldSwap = true;
      evt.detail.isError = false;
    }
  });

  // JS-Island OOB Bridge: subscribe a client widget to a hidden Pulse OOB
  // JSON carrier without destroying or recreating the widget's DOM container.
  window.PulseIsland = {
    mount: function (payloadID, onUpdate, opts) {
      opts = opts || {};
      var attr = opts.attr || "data-pulse-island";

      function makeCtx(reason) {
        return {
          reason: reason,
          isDark: document.documentElement.getAttribute("data-theme") === "dark",
          postInput: function (basePath, name, value) {
            if (typeof htmx === "undefined") return;
            var bp = (basePath || "").replace(/\/+$/, "");
            var vals = {};
            vals[name] = value;
            htmx.ajax("POST", bp + "/_pulse/input/" + encodeURIComponent(name), {
              values: vals,
              swap: "none"
            });
          },
          postAction: function (basePath, name, values) {
            if (typeof htmx === "undefined") return;
            var bp = (basePath || "").replace(/\/+$/, "");
            htmx.ajax("POST", bp + "/_pulse/action/" + encodeURIComponent(name), {
              values: values || {},
              swap: "none"
            });
          }
        };
      }

      function readAndNotify(reason) {
        var host = document.getElementById(payloadID);
        if (!host) return;
        var carrier = host.querySelector("[" + attr + "]");
        if (!carrier) return;
        var raw = carrier.getAttribute(attr);
        if (!raw) return;
        var parsed;
        try {
          parsed = JSON.parse(raw);
        } catch (_) {
          return;
        }
        onUpdate(parsed, makeCtx(reason));
      }

      var onSwap = function (evt) {
        if (evt.detail && evt.detail.target && evt.detail.target.id === payloadID) {
          readAndNotify("oob");
        }
      };
      document.addEventListener("htmx:oobAfterSwap", onSwap);

      var observer = null;
      if (opts.watchTheme && typeof MutationObserver !== "undefined") {
        observer = new MutationObserver(function () {
          readAndNotify("theme");
        });
        observer.observe(document.documentElement, {
          attributes: true,
          attributeFilter: ["data-theme"]
        });
      }

      if (document.readyState === "loading") {
        document.addEventListener("DOMContentLoaded", function () {
          readAndNotify("init");
        }, { once: true });
      } else {
        readAndNotify("init");
      }

      return function destroy() {
        document.removeEventListener("htmx:oobAfterSwap", onSwap);
        if (observer) observer.disconnect();
      };
    }
  };
})();
