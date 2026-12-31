// The installed app's status bar takes the page's colour.
const meta = document.head.appendChild(document.createElement("meta"));
meta.name = "theme-color";
const paint = () => {
  meta.content = getComputedStyle(document.body).backgroundColor;
};
// A stylesheet that arrives changes the colour. So does the loading screen
// when a page replaces it.
document.addEventListener(
  "load",
  ({ target }) => target.sheet && paint(),
  true,
);
new MutationObserver(paint).observe(document.getElementById("app"), {
  childList: true,
});
matchMedia("(prefers-color-scheme: dark)").addEventListener("change", paint);
paint();
