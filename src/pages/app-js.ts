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
})();
`;
