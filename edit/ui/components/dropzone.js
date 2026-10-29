// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

/**
 * Bind a file dropzone (click-to-browse + drag/drop).
 * @param {{
 *   zoneId: string,
 *   inputId: string,
 *   fileNameId?: string,
 *   dragClass?: string,
 *   onFile?: (file: File | null) => void,
 * }} opts
 * @returns {{ getFile: () => File | null, setFile: (file: File | null) => void, clear: () => void }}
 */
export function bindDropzone(opts) {
  const zone = document.getElementById(opts.zoneId);
  const input = document.getElementById(opts.inputId);
  const nameEl = opts.fileNameId ? document.getElementById(opts.fileNameId) : null;
  const dragClass = opts.dragClass || "dragover";
  let selected = null;

  if (!zone || !input) {
    return {
      getFile: () => null,
      setFile: () => {},
      clear: () => {},
    };
  }

  const setFile = (file) => {
    selected = file || null;
    if (selected) {
      if (nameEl) {
        nameEl.textContent = selected.name;
        nameEl.classList.remove("hidden");
      }
      zone.classList.add("has-file");
    } else {
      if (nameEl) nameEl.classList.add("hidden");
      zone.classList.remove("has-file");
      input.value = "";
    }
    if (typeof opts.onFile === "function") opts.onFile(selected);
  };

  input.addEventListener("change", () => setFile(input.files?.[0] || null));

  ["dragenter", "dragover"].forEach((evName) => {
    zone.addEventListener(evName, (e) => {
      e.preventDefault();
      zone.classList.add(dragClass);
    });
  });
  zone.addEventListener("dragleave", () => zone.classList.remove(dragClass));
  zone.addEventListener("drop", (e) => {
    e.preventDefault();
    zone.classList.remove(dragClass);
    const file = e.dataTransfer?.files?.[0];
    if (!file) return;
    try {
      const dt = new DataTransfer();
      dt.items.add(file);
      input.files = dt.files;
    } catch {
      /* some browsers disallow assigning input.files */
    }
    setFile(file);
  });

  return {
    getFile: () => selected || input.files?.[0] || null,
    setFile,
    clear: () => setFile(null),
  };
}
