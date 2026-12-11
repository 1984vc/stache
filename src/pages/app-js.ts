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
        const created = await fetch("/api/stashes", {
          method: "POST",
          credentials: "same-origin",
          headers: { "content-type": "application/json" },
          body: JSON.stringify({ seed: "untitled", title: "Untitled", folder: folder }),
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
          body: JSON.stringify({ from: from, to: to }),
        });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) {
          if (status) {
            status.textContent = data.message || ("Move failed (" + res.status + ")");
            status.className = "status err";
          }
          return;
        }
        window.location.href = to ? "/?folder=" + encodeURIComponent(to) : "/";
      } catch (_) {
        if (status) {
          status.textContent = "Network error while moving.";
          status.className = "status err";
        }
      }
    });
  }
})();
`;
