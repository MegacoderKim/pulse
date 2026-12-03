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
})();
