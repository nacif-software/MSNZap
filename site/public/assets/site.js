// Remember the visitor's language choice; the worker reads this cookie on "/".
document.querySelectorAll('.langs a[data-lang]').forEach(function (a) {
  a.addEventListener('click', function () {
    document.cookie = 'lang=' + a.dataset.lang + '; Path=/; Max-Age=31536000; SameSite=Lax';
  });
});

// Messenger-style "new message" toast: shows once per session, a few seconds in.
(function () {
  var toast = document.getElementById('toast');
  if (!toast) return;
  try { if (sessionStorage.getItem('toastSeen')) return; } catch (e) {}
  var hide = function () {
    toast.classList.remove('show');
    setTimeout(function () { toast.hidden = true; }, 700);
  };
  toast.querySelector('.toast-close').addEventListener('click', hide);
  setTimeout(function () {
    toast.hidden = false;
    void toast.offsetWidth; // commit the hidden position so the slide-in transition runs
    toast.classList.add('show');
    try { sessionStorage.setItem('toastSeen', '1'); } catch (e) {}
    setTimeout(hide, 9000);
  }, 2600);
})();

// Pause the demo video for visitors who prefer reduced motion.
if (window.matchMedia && matchMedia('(prefers-reduced-motion: reduce)').matches) {
  document.querySelectorAll('video[autoplay]').forEach(function (v) {
    v.removeAttribute('autoplay');
    v.pause();
    v.controls = true;
  });
}
