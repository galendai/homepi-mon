// Convert the center square into the same little-endian RGB565 pixels the Pi reads.
const side = 64;
const endpoint = "/api/display/home-image";

async function preparePixels(file) {
  const header = new Uint8Array(await file.slice(0, 8).arrayBuffer());
  const png = [137, 80, 78, 71, 13, 10, 26, 10].every((byte, i) => header[i] === byte);
  const jpeg = header[0] === 255 && header[1] === 216 && header[2] === 255;
  if (!png && !jpeg) throw new Error("Choose a PNG or JPEG image.");

  const bitmap = await createImageBitmap(file, { imageOrientation: "from-image" });
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = side;
  const context = canvas.getContext("2d");
  try {
    const crop = Math.min(bitmap.width, bitmap.height);
    context.fillStyle = "#101517";
    context.fillRect(0, 0, side, side);
    context.imageSmoothingEnabled = crop > side;
    context.imageSmoothingQuality = "high";
    context.drawImage(bitmap, (bitmap.width - crop) / 2, (bitmap.height - crop) / 2,
      crop, crop, 0, 0, side, side);
  } finally {
    bitmap.close();
  }
  const rgba = context.getImageData(0, 0, side, side).data;
  const pixels = new Uint8Array(side * side * 2);
  const view = new DataView(pixels.buffer);
  for (let i = 0; i < side * side; i++) {
    const r = rgba[i * 4] >> 3, g = rgba[i * 4 + 1] >> 2, b = rgba[i * 4 + 2] >> 3;
    view.setUint16(i * 2, (r << 11) | (g << 5) | b, true);
  }
  return pixels;
}

function expand5(value) { return (value << 3) | (value >> 2); }
function expand6(value) { return (value << 2) | (value >> 4); }

function drawPreview(canvas, pixels) {
  const view = new DataView(pixels.buffer);
  const context = canvas.getContext("2d");
  const image = context.createImageData(canvas.width, canvas.height);
  for (let y = 0; y < side; y++) {
    for (let x = 0; x < side; x++) {
      const rgb = view.getUint16((y * side + x) * 2, true);
      const r = expand5(rgb >> 11), g = expand6((rgb >> 5) & 63), b = expand5(rgb & 31);
      // The canvas on the Pi quantizes the dimmed grid color to RGB565 again.
      const gridR = expand5((r * 4 / 5) >> 3);
      const gridG = expand6((g * 4 / 5) >> 2);
      const gridB = expand5((b * 4 / 5) >> 3);
      for (let dy = 0; dy < 4; dy++) {
        for (let dx = 0; dx < 4; dx++) {
          const i = ((y * 4 + dy) * canvas.width + x * 4 + dx) * 4;
          const grid = dx === 3 || dy === 3;
          image.data[i] = grid ? gridR : r;
          image.data[i + 1] = grid ? gridG : g;
          image.data[i + 2] = grid ? gridB : b;
          image.data[i + 3] = 255;
        }
      }
    }
  }
  context.putImageData(image, 0, 0);
}

export function initHomeImage(api) {
  const form = document.getElementById("home-image-form");
  const input = document.getElementById("home-image-file");
  const preview = document.getElementById("home-image-preview");
  const apply = document.getElementById("home-image-apply");
  const restore = document.getElementById("home-image-restore");
  const target = document.getElementById("home-image-target");
  const feedback = document.getElementById("home-image-feedback");
  let revision = "", pixels = null, saving = false, load = 0;

  function message(text, kind) {
    feedback.textContent = text;
    feedback.className = "inline-feedback " + kind;
    feedback.hidden = !text;
  }

  function buttons() {
    input.disabled = saving || !revision;
    apply.disabled = input.disabled || !pixels;
    restore.disabled = input.disabled;
  }

  function clearSelection() {
    pixels = null;
    input.value = "";
    preview.hidden = true;
  }

  async function loadTarget() {
    const request = ++load;
    try {
      const state = await api("GET", endpoint);
      if (request !== load) return;
      const next = state.device_id && state.revision || "";
      if (revision !== next) {
        clearSelection();
        message("", "info");
      }
      revision = next;
      target.textContent = next ? "Paired display · " + state.device_id : "Apply a Display profile to select a target.";
    } catch (error) {
      if (request !== load) return;
      revision = "";
      clearSelection();
      target.textContent = "Saved display unavailable.";
      message(error.message, "error");
    }
    buttons();
  }

  input.addEventListener("change", async () => {
    const file = input.files[0];
    pixels = null;
    preview.hidden = true;
    message(file ? "Preparing preview…" : "", "info");
    buttons();
    if (!file) return;
    try {
      const prepared = await preparePixels(file);
      if (input.files[0] !== file) return;
      drawPreview(document.getElementById("home-image-canvas"), prepared);
      pixels = prepared;
      preview.hidden = false;
      message("Preview ready.", "info");
    } catch (error) {
      if (input.files[0] !== file) return;
      clearSelection();
      message(error.name === "InvalidStateError" ? "The image could not be decoded. Choose another PNG or JPEG." : error.message, "error");
    }
    buttons();
  });

  async function save(method) {
    if (saving || !revision || (method === "PUT" && !pixels)) return;
    const selectedRevision = revision;
    saving = true;
    buttons();
    message(method === "PUT" ? "Writing the image to the Pi…" : "Restoring the built-in image…", "info");
    try {
      await api(method, endpoint, method === "PUT" ? pixels : undefined, selectedRevision);
      if (revision !== selectedRevision) return;
      clearSelection();
      message(method === "PUT" ? "Image saved to the Pi. It appears when HOME refreshes." : "Built-in image restored.", "success");
    } catch (error) {
      if (revision !== selectedRevision) return;
      if (error.status === 409 || error.status === 412) await loadTarget();
      message(error.message, "error");
    } finally {
      saving = false;
      buttons();
    }
  }

  form.addEventListener("submit", event => { event.preventDefault(); save("PUT"); });
  restore.addEventListener("click", () => save("DELETE"));
  return loadTarget;
}
