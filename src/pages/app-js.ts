export const APP_JS = String.raw`(() => {
  const filter = document.querySelector("[data-filter]");
  if (filter) {
    const cards = Array.from(document.querySelectorAll("[data-stash]"));
    const folderPanel = document.querySelector("[data-folder-panel]");
    const results = document.querySelector("[data-search-results]");
    const empty = document.querySelector("[data-empty]");
    const apply = () => {
      const needle = filter.value.trim().toLowerCase();
      const searching = needle !== "";
      if (folderPanel) folderPanel.hidden = searching;
      if (results) results.hidden = !searching;
      if (empty) empty.hidden = searching;
      for (const card of cards) {
        const near = card.dataset.near === "1";
        const matches = !searching || (card.dataset.search || "").includes(needle);
        card.hidden = !matches || (!searching && !near);
      }
    };
    filter.addEventListener("input", apply);
    // The box filters titles instantly; Enter asks AI Search across passages.
    filter.addEventListener("keydown", (event) => {
      if (event.key !== "Enter") return;
      if (filter.dataset.search !== "1") return;
      const query = filter.value.trim();
      if (!query) return;
      event.preventDefault();
      const params = new URLSearchParams({ q: query });
      if (filter.dataset.space) params.set("space", filter.dataset.space);
      window.location.href = "/search?" + params.toString();
    });
  }

  document.addEventListener("click", (event) => {
    const button = event.target.closest("[data-copy]");
    if (!button) return;
    const value = button.getAttribute("data-copy") || "";
    navigator.clipboard?.writeText(value).then(
      () => {
        const previous = button.textContent;
        button.textContent = "Copied";
        setTimeout(() => {
          button.textContent = previous;
        }, 1500);
      },
      () => {},
    );
  });

  // "New doc": create an empty markdown stache and drop straight into the editor.
  const newDoc = document.querySelector("[data-new-doc]");
  if (newDoc) {
    newDoc.addEventListener("click", async () => {
      newDoc.disabled = true;
      newDoc.textContent = "Creating…";
      try {
        const folder = newDoc.dataset.folder || "";
        const space = newDoc.dataset.space || "me";
        const created = await fetch("/api/stashes", {
          method: "POST",
          credentials: "same-origin",
          headers: { "content-type": "application/json" },
          body: JSON.stringify({ seed: "untitled", title: "Untitled", folder: folder, space: space }),
        }).then((res) => res.json());
        if (!created || !created.name) {
          throw new Error((created && created.message) || "could not create the doc");
        }
        const uploaded = await fetch(
          "/api/stashes/" + encodeURIComponent(created.name) + "/files/doc.md",
          {
            method: "PUT",
            credentials: "same-origin",
            headers: { "content-type": "text/markdown; charset=utf-8" },
            body: "# Untitled\n\n",
          },
        );
        if (!uploaded.ok) throw new Error("could not create the doc");
        window.location.href = "/s/" + encodeURIComponent(created.name) + "/?edit=1";
      } catch (err) {
        newDoc.disabled = false;
        newDoc.textContent = "New doc";
        window.alert("Could not create the doc: " + (err && err.message ? err.message : err));
      }
    });
  }

  // Admin folder rename/move. The staches keep their URLs; only the listing
  // changes, so the page reloads onto the new folder.
  const folderDialog = document.getElementById("folder-dialog");
  const folderForm = document.getElementById("folder-form");
  if (folderDialog && folderForm) {
    const pathInput = document.getElementById("folder-path");
    const status = document.getElementById("folder-status");
    let from = "";
    for (const button of document.querySelectorAll("[data-rename-folder]")) {
      button.addEventListener("click", () => {
        from = button.getAttribute("data-folder") || "";
        if (pathInput) pathInput.value = from;
        if (status) {
          status.textContent = "";
          status.className = "status";
        }
        folderDialog.showModal();
      });
    }
    for (const closeBtn of folderDialog.querySelectorAll("[data-close-folder]")) {
      closeBtn.addEventListener("click", () => folderDialog.close());
    }
    folderForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      const to = pathInput ? pathInput.value.trim() : "";
      if (status) {
        status.textContent = "Moving…";
        status.className = "status";
      }
      try {
        const res = await fetch("/api/folders/move", {
          method: "POST",
          credentials: "same-origin",
          headers: { "content-type": "application/json", "x-stache-csrf": "1" },
          body: JSON.stringify({ space: folderDialog.dataset.space || "", from: from, to: to }),
        });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) {
          if (status) {
            status.textContent = data.message || ("Move failed (" + res.status + ")");
            status.className = "status err";
          }
          return;
        }
        const space = folderDialog.dataset.space || "";
        const params = new URLSearchParams();
        if (space) params.set("space", space);
        if (to) params.set("folder", to);
        window.location.href = params.toString() ? "/?" + params.toString() : "/";
      } catch (_) {
        if (status) {
          status.textContent = "Network error while moving.";
          status.className = "status err";
        }
      }
    });
  }
  // Admin space management: create team spaces, edit name/access, delete.
  const spaceAdmin = document.querySelector("[data-space-admin]");
  const spaceDialog = document.getElementById("space-dialog");
  const spaceForm = document.getElementById("space-form");
  if (spaceAdmin) {
    const status = spaceAdmin.querySelector("[data-space-status]");
    const create = spaceAdmin.querySelector("[data-space-create]");
    const rowFor = (id) => spaceAdmin.querySelector('[data-space-row][data-id="' + id + '"]');
    const split = (value) => String(value || "").split(",").map((s) => s.trim()).filter(Boolean);
    let editing = "";

    if (create) {
      create.addEventListener("submit", async (event) => {
        event.preventDefault();
        const name = create.elements.name.value.trim();
        const id = create.elements.id.value.trim();
        const emails = split(create.elements.emails.value);
        if (!name) return;
        if (status) { status.textContent = "Creating…"; status.className = "status"; }
        try {
          const res = await fetch("/api/spaces", {
            method: "POST",
            credentials: "same-origin",
            headers: { "content-type": "application/json", "x-stache-csrf": "1" },
            body: JSON.stringify({
              id: id || undefined,
              name: name,
              allowPublic: create.elements.allowPublic.checked,
              access: { emails: emails },
            }),
          });
          const data = await res.json().catch(() => ({}));
          if (!res.ok) throw new Error(data.message || ("Create failed (" + res.status + ")"));
          window.location.href = "/?space=" + encodeURIComponent(data.id);
        } catch (err) {
          if (status) { status.textContent = err.message || String(err); status.className = "status err"; }
        }
      });
    }

    for (const button of spaceAdmin.querySelectorAll("[data-edit-space]")) {
      button.addEventListener("click", () => {
        if (!spaceDialog || !spaceForm) return;
        editing = button.getAttribute("data-edit-space") || "";
        const row = rowFor(editing);
        if (!row) return;
        spaceForm.elements.name.value = row.dataset.name || "";
        spaceForm.elements.emails.value = row.dataset.emails || "";
        spaceForm.elements.allowPublic.checked = row.dataset.allowPublic === "1";
        const spaceStatus = document.getElementById("space-status");
        if (spaceStatus) { spaceStatus.textContent = ""; spaceStatus.className = "status"; }
        spaceDialog.showModal();
      });
    }

    for (const button of spaceAdmin.querySelectorAll("[data-delete-space]")) {
      button.addEventListener("click", async () => {
        const id = button.getAttribute("data-delete-space") || "";
        const count = Number(button.getAttribute("data-count") || "0");
        const warning = count > 0
          ? "Delete space " + id + " and its " + count + " stache" + (count === 1 ? "" : "s") + "? This cannot be undone."
          : "Delete empty space " + id + "?";
        if (!id || !window.confirm(warning)) return;
        button.disabled = true;
        try {
          const res = await fetch("/api/spaces/" + encodeURIComponent(id) + "?force=1", {
            method: "DELETE",
            credentials: "same-origin",
            headers: { "x-stache-csrf": "1" },
          });
          const data = await res.json().catch(() => ({}));
          if (!res.ok) throw new Error(data.message || ("Delete failed (" + res.status + ")"));
          window.location.href = "/";
        } catch (err) {
          button.disabled = false;
          window.alert(err.message || String(err));
        }
      });
    }

    for (const button of spaceAdmin.querySelectorAll("[data-toggle-search]")) {
      button.addEventListener("click", async () => {
        const id = button.getAttribute("data-toggle-search") || "";
        const enabled = button.getAttribute("data-search-enabled") === "1";
        button.disabled = true;
        try {
          const res = await fetch("/api/spaces/" + encodeURIComponent(id), {
            method: "PATCH",
            credentials: "same-origin",
            headers: { "content-type": "application/json", "x-stache-csrf": "1" },
            body: JSON.stringify({ search: { enabled: !enabled } }),
          });
          const data = await res.json().catch(() => ({}));
          if (!res.ok) throw new Error(data.message || ("Search update failed (" + res.status + ")"));
          window.location.reload();
        } catch (err) {
          button.disabled = false;
          window.alert(err.message || String(err));
        }
      });
    }

    for (const button of spaceAdmin.querySelectorAll("[data-sync-search]")) {
      button.addEventListener("click", async () => {
        const id = button.getAttribute("data-sync-search") || "";
        button.disabled = true;
        const previous = button.textContent;
        button.textContent = "Syncing…";
        try {
          const res = await fetch(
            "/api/spaces/" + encodeURIComponent(id) + "/search/sync",
            {
              method: "POST",
              credentials: "same-origin",
              headers: { "x-stache-csrf": "1" },
            },
          );
          const data = await res.json().catch(() => ({}));
          if (!res.ok) throw new Error(data.message || ("Sync failed (" + res.status + ")"));
          button.textContent = "Started";
        } catch (err) {
          button.disabled = false;
          button.textContent = previous;
          window.alert(err.message || String(err));
        }
      });
    }

    if (spaceDialog && spaceForm) {
      for (const closeBtn of spaceDialog.querySelectorAll("[data-close-space]")) {
        closeBtn.addEventListener("click", () => spaceDialog.close());
      }
      spaceForm.addEventListener("submit", async (event) => {
        event.preventDefault();
        const spaceStatus = document.getElementById("space-status");
        if (spaceStatus) { spaceStatus.textContent = "Saving…"; spaceStatus.className = "status"; }
        const row = rowFor(editing);
        const roles = row ? split(row.dataset.roles) : [];
        try {
          const res = await fetch("/api/spaces/" + encodeURIComponent(editing), {
            method: "PATCH",
            credentials: "same-origin",
            headers: { "content-type": "application/json", "x-stache-csrf": "1" },
            body: JSON.stringify({
              name: spaceForm.elements.name.value.trim(),
              allowPublic: spaceForm.elements.allowPublic.checked,
              access: { emails: split(spaceForm.elements.emails.value), roles: roles },
            }),
          });
          const data = await res.json().catch(() => ({}));
          if (!res.ok) throw new Error(data.message || ("Save failed (" + res.status + ")"));
          window.location.reload();
        } catch (err) {
          if (spaceStatus) { spaceStatus.textContent = err.message || String(err); spaceStatus.className = "status err"; }
        }
      });
    }
  }
})();
`;
