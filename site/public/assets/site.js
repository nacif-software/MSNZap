// Remember the visitor's language choice; the worker reads this cookie on "/".
document.querySelectorAll('.langs a[data-lang]').forEach(function (a) {
  a.addEventListener('click', function () {
    document.cookie = 'lang=' + a.dataset.lang + '; Path=/; Max-Age=31536000; SameSite=Lax';
  });
});

// Messenger-style "new message" toasts, each once per session:
// one a few seconds into the visit (silent), one after the first click or key
// press (with the Messenger sound, since browsers only allow audio after one).
(function () {
  var seen = function (key) { try { return sessionStorage.getItem(key); } catch (e) { return '1'; } };
  var markSeen = function (key) { try { sessionStorage.setItem(key, '1'); } catch (e) {} };
  var visitShownAt = 0;

  function setup(id, key) {
    var toast = document.getElementById(id);
    if (!toast || seen(key)) return null;
    var hide = function () {
      toast.classList.remove('show');
      setTimeout(function () { toast.hidden = true; }, 700);
    };
    toast.querySelector('.toast-close').addEventListener('click', hide);
    return function show() {
      toast.hidden = false;
      void toast.offsetWidth; // commit the hidden position so the slide-in transition runs
      toast.classList.add('show');
      markSeen(key);
      setTimeout(hide, 9000);
    };
  }

  var showVisit = setup('toast', 'toastSeen');
  if (showVisit) setTimeout(function () { showVisit(); visitShownAt = Date.now(); }, 2600);

  var showClick = setup('toast-click', 'toastClickSeen');
  if (!showClick) return;
  var events = ['pointerdown', 'keydown'];
  var onFirstGesture = function () {
    events.forEach(function (e) { removeEventListener(e, onFirstGesture, true); });
    var sound = loadSound(); // must start inside the gesture to unlock audio
    // Keep the visit toast first if it is still due, and wait a beat so a click
    // that leaves the page (a language flag, say) doesn't burn the toast.
    var wait = showVisit && !visitShownAt ? 2600 + 1200 : 700;
    setTimeout(function () {
      showClick();
      sound.then(function (play) { play(); }, function () {});
    }, Math.max(700, wait - performance.now()));
  };
  events.forEach(function (e) { addEventListener(e, onFirstGesture, true); });

  function loadSound() {
    var Ctx = window.AudioContext || window.webkitAudioContext;
    if (!Ctx) return Promise.reject();
    var ctx = new Ctx();
    ctx.resume();
    return fetch('/assets/sound/new-message.mp3')
      .then(function (r) { return r.arrayBuffer(); })
      .then(function (data) { return ctx.decodeAudioData(data); })
      .then(function (buffer) {
        return function () {
          var src = ctx.createBufferSource();
          src.buffer = buffer;
          src.connect(ctx.destination);
          src.start();
        };
      });
  }
})();

// Pause the demo video for visitors who prefer reduced motion.
if (window.matchMedia && matchMedia('(prefers-reduced-motion: reduce)').matches) {
  document.querySelectorAll('video[autoplay]').forEach(function (v) {
    v.removeAttribute('autoplay');
    v.pause();
    v.controls = true;
  });
}
