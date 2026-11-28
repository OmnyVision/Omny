const contactLinks = window.omnyContactLinks;

for (const container of document.querySelectorAll('[data-contacts]')) {
  for (const [kind, name] of [['github', 'GitHub'], ['email', 'Электронная почта']]) {
    const value = contactLinks[kind].trim();
    const item = document.createElement(value ? 'a' : 'span');
    item.className = 'icon-button';
    item.title = value ? name : `${name} — ссылка появится позже`;
    item.setAttribute('aria-label', item.title);
    if (value) item.href = kind === 'email' ? `mailto:${value}` : value;
    else {
      item.setAttribute('role', 'link');
      item.setAttribute('aria-disabled', 'true');
    }
    if (kind === 'github') {
      item.innerHTML = '<svg viewBox="0 0 24 24" width="19" height="19" fill="currentColor" aria-hidden="true"><path d="M12 .8a11.2 11.2 0 0 0-3.54 21.83c.56.1.76-.24.76-.54v-2.12c-3.13.68-3.79-1.33-3.79-1.33-.51-1.29-1.25-1.64-1.25-1.64-1.02-.7.08-.69.08-.69 1.13.08 1.72 1.15 1.72 1.15 1 1.72 2.63 1.22 3.27.93.1-.73.39-1.22.71-1.5-2.5-.29-5.13-1.25-5.13-5.54 0-1.22.44-2.22 1.15-3-.11-.28-.5-1.42.11-2.96 0 0 .94-.3 3.08 1.15a10.7 10.7 0 0 1 5.6 0c2.14-1.45 3.08-1.15 3.08-1.15.61 1.54.22 2.68.11 2.96.72.78 1.15 1.78 1.15 3 0 4.3-2.63 5.25-5.14 5.52.4.35.76 1.03.76 2.08v3.14c0 .3.2.65.77.54A11.2 11.2 0 0 0 12 .8Z"/></svg>';
    } else item.textContent = '@';
    container.append(item);
  }
}

const canvas = document.querySelector('[data-chart]');
const context = canvas?.getContext('2d');

if (context) {
  const values = [30, 33, 39, 33, 36, 30, 47, 41, 44, 36, 52, 61, 53, 57, 42, 45, 33, 39, 35, 36, 32];

  function drawChart() {
    const width = canvas.clientWidth;
    const height = canvas.clientHeight;
    const scale = window.devicePixelRatio || 1;
    canvas.width = Math.round(width * scale);
    canvas.height = Math.round(height * scale);
    context.scale(scale, scale);
    for (const step of [0.2, 0.45, 0.7, 0.95]) {
      context.beginPath();
      context.moveTo(0, height * step);
      context.lineTo(width, height * step);
      context.strokeStyle = '#30383a';
      context.stroke();
    }
    const path = new Path2D();
    values.forEach((value, index) => {
      const x = index * width / (values.length - 1);
      const y = (1 - value / 80) * height;
      if (index === 0) path.moveTo(x, y);
      else path.lineTo(x, y);
    });
    const area = new Path2D(path);
    area.lineTo(width, height);
    area.lineTo(0, height);
    area.closePath();
    const fill = context.createLinearGradient(0, 0, 0, height);
    fill.addColorStop(0, '#24bd6b66');
    fill.addColorStop(1, '#24bd6b08');
    context.fillStyle = fill;
    context.fill(area);
    context.strokeStyle = '#47d483';
    context.lineWidth = 2;
    context.stroke(path);
  }

  new ResizeObserver(drawChart).observe(canvas);
}
