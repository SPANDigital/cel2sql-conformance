// Filters the list of cases on cases.html. Without JavaScript the form stays
// hidden and every case is listed.
(function () {
  "use strict";
  var form = document.getElementById("filter");
  var list = document.getElementById("entries");
  if (!form || !list || !window.URLSearchParams) return;
  var entries = Array.prototype.slice.call(list.querySelectorAll(".entry"));
  var count = document.getElementById("filter-count");
  var none = document.getElementById("no-results");
  var names = ["q", "category", "dialect", "impl", "status"];

  // The units of each entry, as [implementation, dialect, status].
  entries.forEach(function (el) {
    el._units = (el.getAttribute("data-units") || "").split(" ").filter(Boolean).map(function (t) {
      return t.split(":");
    });
    var text = el.querySelector(".entry-text");
    el._text = (text ? text.textContent : el.textContent).toLowerCase();
  });

  var params = new URLSearchParams(window.location.search);
  names.forEach(function (n) {
    var v = params.get(n);
    if (v !== null && form.elements[n]) form.elements[n].value = v;
  });

  function value(n) { return form.elements[n].value; }

  function apply() {
    var q = value("q").trim().toLowerCase();
    var category = value("category"), dialect = value("dialect"), impl = value("impl"), status = value("status");
    var shown = 0;
    entries.forEach(function (el) {
      var ok = (!category || el.getAttribute("data-category") === category) &&
        (!q || el._text.indexOf(q) >= 0);
      if (ok && (dialect || impl || status)) {
        ok = el._units.some(function (u) {
          return (!impl || u[0] === impl) && (!dialect || u[1] === dialect) && (!status || u[2] === status);
        });
      }
      el.hidden = !ok;
      if (ok) shown++;
    });
    count.textContent = shown + " of " + entries.length + " cases";
    none.hidden = shown > 0;

    var out = new URLSearchParams();
    names.forEach(function (n) { if (value(n)) out.set(n, value(n)); });
    var qs = out.toString();
    if (window.history && history.replaceState) {
      history.replaceState(null, "", qs ? "?" + qs : window.location.pathname);
    }
  }

  form.addEventListener("input", apply);
  form.addEventListener("change", apply);
  form.addEventListener("submit", function (e) { e.preventDefault(); });
  form.addEventListener("reset", function () { setTimeout(apply, 0); });
  form.hidden = false;
  apply();
})();
