const status = document.getElementById("details-link-status");
for (const link of document.querySelectorAll("[data-placeholder-link]")) {
  link.addEventListener("click", (event) => {
    if (link.getAttribute("href") === "#") {
      event.preventDefault();
      status.textContent = "This is a placeholder. Replace its href in details.html with your destination link.";
    }
  });
}
