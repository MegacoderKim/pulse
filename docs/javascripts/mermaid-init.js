// Reliable offline Mermaid renderer for MkDocs Material:
// - Uses vendored docs/javascripts/mermaid.min.js (zero external CDN dependency)
// - Uses pre.pulse-mermaid so Material's built-in unpkg loader never collides
// - Re-renders on navigation.instant transitions (document$) and light/dark toggles
(function () {
  function renderMermaid() {
    if (typeof mermaid === "undefined") return;
    var scheme = document.body ? document.body.getAttribute("data-md-color-scheme") : "default";
    var theme = scheme === "slate" ? "dark" : "default";

    mermaid.initialize({
      startOnLoad: false,
      securityLevel: "loose",
      theme: theme,
      flowchart: { htmlLabels: false, curve: "basis" }
    });

    var blocks = document.querySelectorAll("pre.pulse-mermaid, div.pulse-mermaid");
    if (!blocks.length) return;

    blocks.forEach(function (el) {
      var src = el.getAttribute("data-mermaid-src");
      if (!src) {
        src = el.textContent.trim();
      }
      if (!src) return;
      var target = el;
      if (el.tagName.toLowerCase() === "pre") {
        target = document.createElement("div");
        target.className = "pulse-mermaid";
        el.replaceWith(target);
      }
      target.removeAttribute("data-processed");
      target.setAttribute("data-mermaid-src", src);
      target.textContent = src;
    });

    mermaid.run({ querySelector: "div.pulse-mermaid" });
  }

  if (typeof document$ !== "undefined") {
    document$.subscribe(renderMermaid);
  } else {
    document.addEventListener("DOMContentLoaded", renderMermaid);
  }

  var observer = new MutationObserver(function (mutations) {
    for (var i = 0; i < mutations.length; i++) {
      if (mutations[i].attributeName === "data-md-color-scheme") {
        renderMermaid();
        break;
      }
    }
  });
  if (document.body) {
    observer.observe(document.body, { attributes: true });
  }
})();
