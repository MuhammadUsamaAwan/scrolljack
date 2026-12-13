// Scrolljack UI: progressive enhancement over server-rendered HTML.
(() => {
  "use strict";

  const $ = (sel, root = document) => root.querySelector(sel);
  const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

  // ---- Fragments -------------------------------------------------------

  async function fetchHTML(url, options = {}) {
    const res = await fetch(url, {
      ...options,
      headers: { "X-Requested-With": "fetch", ...(options.headers || {}) },
    });
    const text = await res.text();
    return { ok: res.ok, html: text };
  }

  async function loadInto(slot, url) {
    slot.innerHTML = '<p class="muted small loading">Loading…</p>';
    try {
      const { html } = await fetchHTML(url);
      slot.innerHTML = html;
    } catch (err) {
      slot.innerHTML = `<p class="error">Could not load: ${escapeHTML(String(err))}</p>`;
    }
  }

  // Lazy-load <details data-src> the first time they open.
  document.addEventListener(
    "toggle",
    (e) => {
      const d = e.target;
      if (!(d instanceof HTMLDetailsElement) || !d.open || !d.dataset.src || d.dataset.loaded) return;
      d.dataset.loaded = "1";
      const slot = $(":scope > .slot", d);
      if (slot) loadInto(slot, d.dataset.src);
    },
    true,
  );

  document.addEventListener("click", (e) => {
    const t = e.target.closest("[data-load], [data-toggle-next-row], [data-expand-all], [data-collapse-all]");
    if (!t) return;
    if (t.dataset.load) {
      loadInto(t.closest(".slot"), t.dataset.load);
    } else if (t.hasAttribute("data-toggle-next-row")) {
      const row = t.closest("tr").nextElementSibling;
      if (row) row.hidden = !row.hidden;
    } else if (t.hasAttribute("data-expand-all")) {
      $$("details.group").forEach((d) => { if (!d.hidden) d.open = true; });
    } else if (t.hasAttribute("data-collapse-all")) {
      $$("details.group, details.mod").forEach((d) => (d.open = false));
    }
  });

  // ---- Forms -----------------------------------------------------------

  document.addEventListener("submit", (e) => {
    const form = e.target;
    if (form.dataset.confirm && !confirm(form.dataset.confirm)) {
      e.preventDefault();
      return;
    }
    if (form.hasAttribute("data-async")) {
      e.preventDefault();
      submitAsync(form);
    }
    // The request waits for the folder dialog; show that it's open.
    if (form.classList.contains("folder-pick")) {
      form.classList.add("busy");
      $("button", form).textContent = "Waiting for the folder dialog…";
    }
  });

  document.addEventListener("change", (e) => {
    const input = e.target;
    if (input.hasAttribute("data-autosubmit") && input.form) {
      if (input.form.hasAttribute("data-async")) submitAsync(input.form);
      else input.form.submit();
    }
  });

  // Async tool forms (patching, FOMOD detection): upload with progress and
  // render the returned fragment in the following .result element.
  function submitAsync(form) {
    const result = form.nextElementSibling;
    const file = $('input[type="file"]', form)?.files?.[0];
    result.innerHTML = `<div class="working"><div class="bar"><span></span></div><p class="muted small">${
      file ? `Sending ${escapeHTML(file.name)}…` : "Working…"
    }</p></div>`;
    const bar = $(".bar span", result);
    const label = $(".working p", result);
    form.classList.add("busy");

    const xhr = new XMLHttpRequest();
    xhr.open("POST", form.action);
    xhr.setRequestHeader("X-Requested-With", "fetch");
    xhr.upload.onprogress = (ev) => {
      if (!ev.lengthComputable) return;
      const pct = (ev.loaded / ev.total) * 100;
      bar.style.width = pct + "%";
      if (pct >= 100) label.textContent = "Processing… large archives can take a minute.";
    };
    xhr.onload = () => {
      form.classList.remove("busy");
      result.innerHTML = xhr.responseText;
      const input = $('input[type="file"]', form);
      if (input) input.value = "";
    };
    xhr.onerror = () => {
      form.classList.remove("busy");
      result.innerHTML = '<p class="error">Request failed. Is Scrolljack still running?</p>';
    };
    xhr.send(new FormData(form));
  }

  // ---- Import ----------------------------------------------------------

  const dropzone = $("#dropzone");
  if (dropzone) {
    const input = $("#import-file");
    const progress = $("#import-progress");
    const bar = $("#import-bar");
    const log = $("#import-log");

    const addLine = (text, cls) => {
      const li = document.createElement("li");
      li.textContent = text;
      if (cls) li.className = cls;
      log.appendChild(li);
      return li;
    };

    const start = (file) => {
      if (!file) return;
      if (!file.name.toLowerCase().endsWith(".wabbajack")) {
        progress.hidden = false;
        log.innerHTML = "";
        addLine(`${file.name} is not a .wabbajack file.`, "err");
        return;
      }
      progress.hidden = false;
      dropzone.classList.add("busy");
      log.innerHTML = "";
      bar.style.width = "0";
      const uploading = addLine(`Uploading ${file.name}…`);

      const form = new FormData();
      form.append("file", file);
      const xhr = new XMLHttpRequest();
      xhr.open("POST", "/import");
      xhr.upload.onprogress = (ev) => {
        if (ev.lengthComputable) {
          const pct = Math.round((ev.loaded / ev.total) * 100);
          bar.style.width = pct + "%";
          uploading.textContent = `Uploading ${file.name}… ${pct}%`;
        }
      };
      xhr.onload = () => {
        if (xhr.status !== 200) {
          addLine(xhr.responseText || "Upload failed.", "err");
          dropzone.classList.remove("busy");
          return;
        }
        uploading.remove();
        follow(JSON.parse(xhr.responseText).job);
      };
      xhr.onerror = () => {
        addLine("Upload failed. Is Scrolljack still running?", "err");
        dropzone.classList.remove("busy");
      };
      xhr.send(form);
    };

    const follow = (job, sync) => {
      bar.classList.add("indeterminate");
      const es = new EventSource(`/import/${job}/events`);
      es.addEventListener("log", (ev) => addLine(JSON.parse(ev.data)));
      es.addEventListener("done", (ev) => {
        es.close();
        bar.classList.remove("indeterminate");
        dropzone.classList.remove("busy");
        const res = JSON.parse(ev.data);
        const last = log.lastElementChild;
        if (sync) {
          // Show what changed; on failure keep the log up until the user reloads.
          last?.classList.add(res.failed ? "err" : "ok");
          const li = addLine("");
          li.innerHTML = '<a class="btn" href="/">Refresh library</a>';
          if (!res.failed) setTimeout(() => window.location.reload(), 800);
          return;
        }
        if (res.failed) {
          last?.classList.add("err");
          return;
        }
        bar.style.width = "100%";
        last?.classList.add("ok");
        const li = addLine("");
        li.innerHTML = `<a class="btn" href="/modlists/${encodeURIComponent(res.id)}">Open guide →</a>`;
        setTimeout(() => (window.location.href = `/modlists/${encodeURIComponent(res.id)}`), 1200);
      });
      es.onerror = () => {
        es.close();
        dropzone.classList.remove("busy");
        addLine("Lost connection to Scrolljack.", "err");
      };
    };

    input.addEventListener("change", () => start(input.files[0]));
    ["dragenter", "dragover"].forEach((t) =>
      dropzone.addEventListener(t, (e) => {
        e.preventDefault();
        dropzone.classList.add("over");
      }),
    );
    ["dragleave", "drop"].forEach((t) =>
      dropzone.addEventListener(t, (e) => {
        e.preventDefault();
        dropzone.classList.remove("over");
      }),
    );
    dropzone.addEventListener("drop", (e) => start(e.dataTransfer.files[0]));

    // The library is catching up with the linked folders.
    if (progress.dataset.sync) {
      dropzone.classList.add("busy");
      follow(progress.dataset.sync, true);
    }
  }

  // ---- Filtering -------------------------------------------------------

  // Library search.
  $$("input[data-filter]").forEach((input) => {
    const items = $$(input.dataset.filter);
    const empty = $("[data-filter-empty]");
    input.addEventListener("input", () => {
      const q = input.value.trim().toLowerCase();
      let shown = 0;
      items.forEach((el) => {
        const match = !q || el.dataset.name.includes(q);
        el.hidden = !match;
        if (match) shown++;
      });
      if (empty) empty.hidden = shown > 0;
    });
  });

  // Mod search + hide disabled.
  const modSearch = $("#mod-search");
  if (modSearch) {
    const hideDisabled = $("#hide-disabled");
    const empty = $("#mod-empty");
    const groups = $$("details.group");
    const storageKey = "scrolljack.hideDisabled";
    try {
      hideDisabled.checked = localStorage.getItem(storageKey) === "1";
    } catch {}

    const apply = () => {
      const q = modSearch.value.trim().toLowerCase();
      const hide = hideDisabled.checked;
      let total = 0;
      groups.forEach((g) => {
        let shown = 0;
        $$(".mod", g).forEach((m) => {
          const match = (!q || m.dataset.name.includes(q)) && !(hide && m.classList.contains("disabled"));
          m.hidden = !match;
          if (match) shown++;
        });
        g.hidden = shown === 0 && (q || hide);
        if (q && shown > 0) g.open = true;
        total += shown;
      });
      empty.hidden = total > 0;
    };

    let timer;
    modSearch.addEventListener("input", () => {
      clearTimeout(timer);
      timer = setTimeout(apply, 120);
    });
    hideDisabled.addEventListener("change", () => {
      try {
        localStorage.setItem(storageKey, hideDisabled.checked ? "1" : "0");
      } catch {}
      apply();
    });
    if (hideDisabled.checked) apply();
  }

  // Archive comparison: summary chips jump to their section; filter rows.
  document.addEventListener("click", (e) => {
    const chip = e.target.closest("[data-open-section]");
    if (!chip) return;
    e.preventDefault();
    const sec = $(`details[data-section="${chip.dataset.openSection}"]`, chip.closest(".compare"));
    if (!sec) return;
    sec.open = true;
    sec.scrollIntoView({ behavior: "smooth", block: "start" });
    sec.classList.add("flash");
    setTimeout(() => sec.classList.remove("flash"), 900);
  });
  document.addEventListener("input", (e) => {
    const input = e.target;
    if (!input.matches("[data-row-filter]")) return;
    const q = input.value.trim().toLowerCase();
    $$("details.csection[data-section]", input.closest(".compare")).forEach((sec) => {
      let shown = 0;
      $$("tbody tr", sec).forEach((tr) => {
        const match = !q || tr.dataset.name.includes(q);
        tr.hidden = !match;
        if (match) shown++;
      });
      if (q && shown) sec.open = true;
      sec.hidden = q !== "" && shown === 0;
    });
  });

  // Hide broken images (e.g. a modlist without a picture).
  $$("img[data-hide-on-error]").forEach((img) => {
    const hide = () => img.closest(".banner, .thumb")?.classList.add("noimg");
    if (img.complete && img.naturalWidth === 0) hide();
    img.addEventListener("error", hide);
  });

  function escapeHTML(s) {
    return s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);
  }
})();
