(() => {
  const maxLinks = 3;
  const form = document.querySelector('#linkForm');
  const urlInput = document.querySelector('#videoUrls');
  const pasteButton = document.querySelector('#pasteButton');
  const clearButton = document.querySelector('#clearButton');
  const submitButton = document.querySelector('#submitButton');
  const formMessage = document.querySelector('#formMessage');
  const linkCounter = document.querySelector('#linkCounter');
  const resultsSection = document.querySelector('#resultsSection');
  const resultsGrid = document.querySelector('#resultsGrid');
  const resultsSubtitle = document.querySelector('#resultsSubtitle');
  const downloadAllButton = document.querySelector('#downloadAllButton');
  const multiDownloadNote = document.querySelector('#multiDownloadNote');

  let isLoading = false;
  let cards = [];

  function setFormMessage(message, type = 'error') {
    formMessage.textContent = message;
    formMessage.classList.toggle('is-success', type === 'success');
    formMessage.classList.toggle('is-error', type === 'error' && Boolean(message));
  }

  function parseLinks(value) {
    const links = value.split(/\r?\n/).map((item) => item.trim()).filter(Boolean);
    if (links.length === 0) return { links: [], error: 'Добавь хотя бы одну ссылку — по одной на строке.' };
    if (links.length > maxLinks) return { links: [], error: 'Можно добавить не больше трёх ссылок за один раз.' };

    const unique = new Set();
    for (const link of links) {
      if (link.length > 2048) return { links: [], error: 'Одна из ссылок слишком длинная.' };
      let parsed;
      try {
        parsed = new URL(link);
      } catch {
        return { links: [], error: 'Проверь ссылку: похоже, в ней опечатка.' };
      }
      if (parsed.protocol !== 'https:' || parsed.username || parsed.password || !parsed.hostname) {
        return { links: [], error: 'Используй обычную HTTPS-ссылку без логина и пароля.' };
      }
      if (unique.has(parsed.href)) return { links: [], error: 'Одинаковая ссылка добавлена несколько раз.' };
      unique.add(parsed.href);
    }
    return { links: [...unique], error: '' };
  }

  function resizeURLInput() {
    urlInput.style.height = 'auto';
    const nextHeight = Math.min(Math.max(urlInput.scrollHeight, 44), 82);
    urlInput.style.height = `${nextHeight}px`;
    urlInput.style.overflowY = urlInput.scrollHeight > 82 ? 'auto' : 'hidden';
  }

  function updateCounter() {
    const count = urlInput.value.split(/\r?\n/).filter((item) => item.trim()).length;
    linkCounter.firstChild.textContent = String(count);
    linkCounter.classList.toggle('is-over-limit', count > maxLinks);
    resizeURLInput();
  }

  function setLoading(loading) {
    isLoading = loading;
    form.classList.toggle('is-loading', loading);
    submitButton.disabled = loading;
    urlInput.readOnly = loading;
    pasteButton.disabled = loading;
    clearButton.disabled = loading;
    submitButton.setAttribute('aria-busy', String(loading));
  }

  function formatFileSize(value) {
    if (!Number.isFinite(value) || value <= 0) return 'Размер неизвестен';
    const units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
    let size = value;
    let unit = 0;
    while (size >= 1024 && unit < units.length - 1) {
      size /= 1024;
      unit += 1;
    }
    return `${size.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`;
  }

  function safeThumbnailURL(value) {
    if (typeof value !== 'string' || value.length > 2048) return '';
    try {
      const parsed = new URL(value);
      if (parsed.protocol !== 'https:' || parsed.username || parsed.password) return '';
      return parsed.href;
    } catch {
      return '';
    }
  }

  function createElement(tag, className, text) {
    const element = document.createElement(tag);
    if (className) element.className = className;
    if (text !== undefined) element.textContent = text;
    return element;
  }

  function createCard(url, index) {
    const card = { url, index, data: null, status: 'loading', root: null, message: null, downloadButton: null, audioDownloadButton: null, formatSelect: null, qualityWrap: null };
    const root = createElement('article', 'result-card is-loading');
    root.setAttribute('aria-busy', 'true');

    const media = createElement('div', 'card-media');
    const mediaPlaceholder = createElement('div', 'card-media-placeholder');
    mediaPlaceholder.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m9 6 10 6-10 6V6Z"/></svg><span>ПОЛУЧАЕМ ПРЕВЬЮ</span>';
    const image = createElement('img', 'card-thumbnail');
    image.alt = 'Превью видео';
    image.referrerPolicy = 'no-referrer';
    image.hidden = true;
    media.append(image, mediaPlaceholder);

    const body = createElement('div', 'card-body');
    const topLine = createElement('div', 'card-topline');
    const source = createElement('span', 'source-label', new URL(url).hostname.replace(/^www\./, ''));
    const status = createElement('span', 'card-status is-loading', 'Обрабатываем');
    topLine.append(source, status);

    const title = createElement('h3', 'card-title', 'Получаем информацию о видео…');
    const urlText = createElement('p', 'card-url', url);
    const meta = createElement('div', 'card-meta');
    const fps = createElement('span', 'meta-chip', 'FPS —');
    const size = createElement('span', 'meta-chip', 'Размер —');
    meta.append(fps, size);

    const qualityWrap = createElement('label', 'quality-control');
    const qualityLabel = createElement('span', '', 'Качество видео');
    const formatSelect = createElement('select', 'quality-select');
    formatSelect.setAttribute('aria-label', 'Качество видео');
    qualityWrap.append(qualityLabel, formatSelect);

    const actions = createElement('div', 'card-actions');
    const downloadButton = createElement('button', 'card-download-button', 'Скачать видео');
    downloadButton.type = 'button';
    downloadButton.disabled = true;
    downloadButton.addEventListener('click', () => triggerDownload(card, 'video'));

    const audioDownloadButton = createElement('button', 'card-audio-button', 'Скачать MP3');
    audioDownloadButton.type = 'button';
    audioDownloadButton.disabled = true;
    audioDownloadButton.addEventListener('click', () => triggerDownload(card, 'audio'));
    actions.append(downloadButton, audioDownloadButton);

    const message = createElement('p', 'card-message');
    message.setAttribute('role', 'status');
    message.setAttribute('aria-live', 'polite');

    body.append(topLine, title, urlText, meta, qualityWrap, actions, message);
    root.append(media, body);
    card.root = root;
    card.image = image;
    card.mediaPlaceholder = mediaPlaceholder;
    card.statusLabel = status;
    card.title = title;
    card.fps = fps;
    card.size = size;
    card.message = message;
    card.downloadButton = downloadButton;
    card.audioDownloadButton = audioDownloadButton;
    card.formatSelect = formatSelect;
    card.qualityWrap = qualityWrap;
    card.source = source;
    return card;
  }

  function fillFormats(card, formats) {
    card.formatSelect.replaceChildren();
    const auto = createElement('option', '', 'Автоматически — лучшее качество');
    auto.value = '';
    card.formatSelect.append(auto);
    if (!Array.isArray(formats)) return;

    const seen = new Set();
    for (const format of formats.slice(0, 100)) {
      if (!format || typeof format.format_id !== 'string') continue;
      if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(format.format_id)) continue;
      if (seen.has(format.format_id)) continue;
      seen.add(format.format_id);
      const label = Number.isFinite(format.height) && format.height > 0
        ? `${Math.round(format.height)}p · ${format.format_id}`
        : `Вариант ${format.format_id}`;
      const option = createElement('option', '', label);
      option.value = format.format_id;
      card.formatSelect.append(option);
    }
  }

  function setCardSuccess(card, data) {
    card.data = data;
    card.status = 'success';
    card.root.classList.remove('is-loading', 'is-error');
    card.root.classList.add('is-ready');
    card.root.setAttribute('aria-busy', 'false');
    card.statusLabel.textContent = 'Готово';
    card.statusLabel.className = 'card-status is-success';
    card.title.textContent = typeof data.title === 'string' && data.title.trim() ? data.title.trim() : 'Видео без названия';
    card.fps.textContent = Number.isFinite(data.fps) && data.fps > 0 ? `${Math.round(data.fps * 10) / 10} FPS` : 'FPS не указан';
    card.size.textContent = formatFileSize(data.file_size);
    fillFormats(card, data.formats);
    const thumbnail = safeThumbnailURL(data.thumbnail);
    if (thumbnail) {
      card.image.onload = () => {
        card.image.hidden = false;
        card.mediaPlaceholder.hidden = true;
      };
      card.image.onerror = () => {
        card.image.hidden = true;
        card.mediaPlaceholder.hidden = false;
      };
      card.image.src = thumbnail;
    }
    card.downloadButton.disabled = false;
    card.audioDownloadButton.disabled = false;
    card.message.textContent = '';
  }

  function setCardError(card, message) {
    card.status = 'error';
    card.root.classList.remove('is-loading', 'is-ready');
    card.root.classList.add('is-error');
    card.root.setAttribute('aria-busy', 'false');
    card.statusLabel.textContent = 'Не получилось';
    card.statusLabel.className = 'card-status is-error';
    card.title.textContent = 'Ой, что-то сломалось';
    card.fps.textContent = 'Информация недоступна';
    card.size.textContent = 'Попробуй другую ссылку';
    card.qualityWrap.hidden = true;
    card.downloadButton.disabled = true;
    card.audioDownloadButton.disabled = true;
    card.message.textContent = message;
    card.mediaPlaceholder.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 8v5m0 3h.01M10.3 3.8 2.7 17a2 2 0 0 0 1.7 3h15.2a2 2 0 0 0 1.7-3L13.7 3.8a2 2 0 0 0-3.4 0Z"/></svg><span>НЕ УДАЛОСЬ ПОЛУЧИТЬ ВИДЕО</span>';
  }

  function retryDelay(response) {
    const raw = response.headers.get('Retry-After');
    const seconds = Number.parseInt(raw || '1', 10);
    return Number.isFinite(seconds) ? Math.min(Math.max(seconds, 1), 3600) : 1;
  }

  async function getVideoInfo(url) {
    const endpoint = new URL('/api/v1/video/info', window.location.origin);
    endpoint.searchParams.set('url', url);
    let response;
    try {
      response = await fetch(endpoint, {
        method: 'POST',
        headers: { Accept: 'application/json' },
        cache: 'no-store',
        credentials: 'same-origin',
        redirect: 'error'
      });
    } catch {
      throw new Error('Не удалось связаться с сервером. Проверь соединение и попробуй ещё раз.');
    }

    let payload = {};
    try {
      payload = await response.json();
    } catch {
      throw new Error('Сервер ответил неожиданным образом. Попробуй ещё раз чуть позже.');
    }

    if (!response.ok) {
      if (response.status === 429) {
        const wait = retryDelay(response);
        if (payload.code === 'concurrency_limit') {
          throw new Error(`Уже выполняются три задачи. Подожди ${wait} сек. или дождись завершения одной из загрузок.`);
        }
        throw new Error(`Похоже, запросов слишком много. Подожди ${wait} сек. и попробуй снова.`);
      }
      if (response.status === 400) {
        throw new Error(typeof payload.error === 'string' ? payload.error : 'Эта ссылка не поддерживается. Проверь адрес.');
      }
      if (response.status === 502 || response.status === 503 || response.status === 504) {
        throw new Error(typeof payload.error === 'string' ? payload.error : 'Ой, что-то сломалось. Источник временно не отвечает. Попробуй позже.');
      }
      throw new Error(typeof payload.error === 'string' ? payload.error : 'Ой, что-то сломалось. Попробуй ещё раз позже.');
    }

    if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
      throw new Error('Сервер вернул неполную информацию о видео.');
    }
    return payload;
  }

  function buildDownloadURL(card, mode) {
    const endpoint = new URL('/api/v1/video/download', window.location.origin);
    endpoint.searchParams.set('url', card.url);
    endpoint.searchParams.set('mode', mode);
    if (mode === 'video' && card.formatSelect.value) {
      endpoint.searchParams.set('format_id', card.formatSelect.value);
    }
    return endpoint.href;
  }

  function triggerDownload(card, mode = 'video') {
    if (!card || card.status !== 'success') return;
    const link = document.createElement('a');
    link.href = buildDownloadURL(card, mode);
    link.hidden = true;
    link.rel = 'noopener';
    document.body.append(link);
    link.click();
    link.remove();
    card.message.textContent = mode === 'audio'
      ? 'Запрос на скачивание MP3 отправлен браузеру.'
      : 'Запрос на скачивание видео отправлен браузеру.';
  }

  function updateDownloadAll() {
    const readyCount = cards.filter((card) => card.status === 'success').length;
    downloadAllButton.disabled = readyCount === 0;
    downloadAllButton.querySelector('span').textContent = `Скачать всё видео (${readyCount})`;
    multiDownloadNote.hidden = readyCount < 2;
    resultsSubtitle.textContent = `${readyCount} из ${cards.length} ${readyCount === 1 ? 'ссылка готова' : 'ссылок готово'} к загрузке`;
  }

  async function submitLinks(event) {
    event.preventDefault();
    if (isLoading) return;
    setFormMessage('');
    const parsed = parseLinks(urlInput.value);
    if (parsed.error) {
      setFormMessage(parsed.error);
      urlInput.focus();
      return;
    }

    setLoading(true);
    cards = parsed.links.map((url, index) => createCard(url, index));
    resultsGrid.replaceChildren(...cards.map((card) => card.root));
    resultsSection.hidden = false;
    resultsSubtitle.textContent = `Проверяем ${cards.length} ${cards.length === 1 ? 'ссылку' : 'ссылки'} одновременно…`;
    downloadAllButton.disabled = true;
    multiDownloadNote.hidden = true;
    resultsSection.scrollIntoView({ behavior: 'smooth', block: 'start' });

    const outcomes = await Promise.allSettled(cards.map((card) => getVideoInfo(card.url)));
    outcomes.forEach((outcome, index) => {
      const card = cards[index];
      if (outcome.status === 'fulfilled') {
        setCardSuccess(card, outcome.value);
      } else {
        const message = outcome.reason instanceof Error
          ? outcome.reason.message
          : 'Ой, что-то сломалось. Попробуй ещё раз позже.';
        setCardError(card, message);
      }
    });

    updateDownloadAll();
    const readyCount = cards.filter((card) => card.status === 'success').length;
    if (readyCount === cards.length) {
      setFormMessage(`Готово! Нашли ${readyCount} ${readyCount === 1 ? 'видео' : 'видео'}. Результаты уже ниже.`, 'success');
    } else if (readyCount > 0) {
      setFormMessage(`Получилось обработать ${readyCount} из ${cards.length}. Ошибки показаны в карточках ниже.`, 'error');
    } else {
      setFormMessage('Не удалось обработать ссылки. Проверь их и попробуй ещё раз.', 'error');
    }
    setLoading(false);
  }

  form.addEventListener('submit', submitLinks);

  pasteButton.addEventListener('click', async () => {
    if (!navigator.clipboard || typeof navigator.clipboard.readText !== 'function') {
      setFormMessage('Браузер не разрешил доступ к буферу. Вставь ссылки вручную.');
      urlInput.focus();
      return;
    }
    try {
      const value = await navigator.clipboard.readText();
      if (!value.trim()) {
        setFormMessage('Буфер обмена пуст. Скопируй ссылку и попробуй снова.');
        return;
      }
      urlInput.value = value.trim();
      updateCounter();
      setFormMessage('Ссылки вставлены. Можно запускать проверку.', 'success');
      urlInput.focus();
    } catch {
      setFormMessage('Не получилось прочитать буфер обмена. Вставь ссылки вручную.');
      urlInput.focus();
    }
  });

  clearButton.addEventListener('click', () => {
    urlInput.value = '';
    updateCounter();
    setFormMessage('');
    urlInput.focus();
  });

  urlInput.addEventListener('input', () => {
    updateCounter();
    if (formMessage.textContent) setFormMessage('');
  });


  downloadAllButton.addEventListener('click', () => {
    const readyCards = cards.filter((card) => card.status === 'success');
    if (readyCards.length === 0) return;
    readyCards.forEach((card) => triggerDownload(card, 'video'));
  });

  updateCounter();
})();
