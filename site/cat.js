// The cat's eyes follow the pointer.
if (!matchMedia('(prefers-reduced-motion: reduce)').matches) {
  const eyes = document.querySelectorAll('.eyes i');
  addEventListener('pointermove', e => {
    for (const eye of eyes) {
      const face = eye.parentElement.getBoundingClientRect();
      const dx = e.clientX - (face.left + face.width / 2), dy = e.clientY - (face.top + face.height / 2);
      const far = Math.hypot(dx, dy) || 1, by = Math.min(14, far / 20);
      eye.style.setProperty('--x', `${dx / far * by}px`);
      eye.style.setProperty('--y', `${dy / far * by}px`);
    }
  }, { passive: true });
}
