(() => {
  const DARK = "dark";
  const LIGHT = "light";
  const root = document.documentElement;
  const body = document.body;
  const themeColor = document.querySelector('meta[name="theme-color"]');

  const writeStoredTheme = (theme) => {
    try {
      localStorage.setItem("theme", theme);
    } catch (error) {
      // Ignore storage write failures (e.g. privacy mode).
    }
  };

  const applyTheme = (theme) => {
    const isDark = theme === DARK;
    root.dataset.theme = isDark ? DARK : LIGHT;
    root.style.colorScheme = isDark ? DARK : LIGHT;
    body.classList.toggle("dark", isDark);

    if (themeColor) {
      themeColor.setAttribute("content", isDark ? "#212529" : "#ffffff");
    }
  };

  applyTheme(root.dataset.theme === DARK ? DARK : LIGHT);

  const modeButton = document.getElementById("mode");
  if (!modeButton) {
    return;
  }

  modeButton.addEventListener("click", () => {
    const nextTheme = root.dataset.theme === DARK ? LIGHT : DARK;
    applyTheme(nextTheme);
    writeStoredTheme(nextTheme);
  });
})();
