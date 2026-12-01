const KEY = "warpdock_theme";

// Runs before first paint: the saved choice wins, else the OS scheme, so there is no light flash.
export const THEME_SCRIPT = `document.documentElement.classList.toggle("dark", (localStorage.getItem("${KEY}") ?? (matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light")) === "dark")`;

export const toggleTheme = () => {
  const dark = document.documentElement.classList.toggle("dark");
  localStorage.setItem(KEY, dark ? "dark" : "light");
};
