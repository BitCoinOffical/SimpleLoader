(() => {
  'use strict';
  if (!['simpleloader.ru', 'www.simpleloader.ru'].includes(location.hostname) ||
      location.protocol !== 'https:' || window.self !== window.top) return;

  const key = 'sl.analytics.v1';
  const id = 115256542;
  let started = false;
  let choice;
  try { choice = localStorage.getItem(key); } catch {}

  function start() {
    if (started) return;
    started = true;
    const ym = window.ym = window.ym || function () {
      (ym.a = ym.a || []).push(arguments);
    };
    ym.l = Date.now();
    const tag = document.createElement('script');
    tag.async = true;
    tag.src = 'https://mc.yandex.ru/metrika/tag.js?id=' + id;
    document.head.append(tag);
    let referrer = '';
    try {
      const from = new URL(document.referrer);
      if (['http:', 'https:'].includes(from.protocol)) referrer = from.origin;
    } catch {}
    ym(id, 'init', {
      url: location.origin + location.pathname, referrer,
      accurateTrackBounce: true, webvisor: false, clickmap: false,
      trackLinks: false, ecommerce: false, trackHash: false
    });
  }

  const slot = document.querySelector('.hero, .legal > header');
  const footer = document.querySelector('.site-footer, .legal article');
  if (!slot || !footer) return;
  const panel = document.createElement('aside');
  panel.className = 'analytics-choice';
  panel.setAttribute('aria-label', 'Настройки аналитики');
  panel.innerHTML = `
    <div class="analytics-copy">
      <strong>Разрешить Яндекс Метрику?</strong>
      <div>Статистика посещений помогает улучшать сайт. Скачивание работает и без неё.</div>
      <details>
        <summary>Согласие на аналитику</summary>
        Нажимая «Разрешить», я разрешаю владельцу simpleloader.ru использовать cookie
        и передавать ООО «ЯНДЕКС» мой IP-адрес, идентификаторы cookie, сведения о браузере,
        устройстве, посещённых страницах, времени и источнике перехода для анализа посещаемости.
        Согласие можно отозвать кнопкой «Отключить аналитику» внизу страницы.
        <a href="/privacy/#ads">Подробнее об обработке данных</a>
      </details>
    </div>
    <div class="analytics-actions">
      <button type="button" value="yes">Разрешить</button>
      <button type="button" value="no">Отказаться</button>
    </div>`;
  slot.after(panel);
  const settings = document.createElement('button');
  settings.type = 'button';
  settings.className = 'analytics-settings';
  footer.append(settings);

  function render() {
    panel.hidden = choice === 'yes' || choice === 'no';
    settings.textContent = choice === 'yes' ? 'Отключить аналитику' : 'Настройки аналитики';
    if (choice === 'yes') start();
  }
  function change(value, save = true) {
    choice = value;
    if (save) { try { localStorage.setItem(key, value); } catch {} }
    if (started && value !== 'yes') {
      try { window.ym(id, 'destruct'); } catch {}
      started = false;
    }
    render();
  }
  settings.onclick = () => {
    if (choice === 'yes') return change('no');
    panel.hidden = false;
    panel.querySelector('button').focus();
  };
  panel.onclick = event => {
    if (event.target.tagName === 'BUTTON') change(event.target.value);
  };
  window.addEventListener('storage', event => {
    if (event.key === key || event.key === null) change(event.newValue, false);
  });
  render();
})();
