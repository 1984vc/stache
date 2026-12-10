export const APP_JS = String.raw`(() => {
  const filter = document.querySelector("[data-filter]");
  if (filter) {
    const cards = Array.from(document.querySelectorAll("[data-stash]"));
    filter.addEventListener("input", () => {
      const needle = filter.value.trim().toLowerCase();
      for (const card of cards) {
        card.hidden = needle !== "" && !(card.dataset.search || "").includes(needle);
      }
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
        const created = await fetch("/api/stashes", {
          method: "POST",
          credentials: "same-origin",
          headers: { "content-type": "application/json" },
          body: JSON.stringify({ seed: "untitled", title: "Untitled" }),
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
})();
`;
