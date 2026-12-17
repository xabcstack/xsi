(function () {
  'use strict';

  function initWall() {
    const status = document.getElementById('wallStatus');
    const grid = document.getElementById('wallGrid');
    const empty = document.getElementById('wallEmpty');

    if (!status || !grid || !empty) {
      return;
    }

    const safeUrl = function (value, protocols, allowSameOriginPath) {
      if (!value) {
        return null;
      }
      try {
        const raw = String(value).trim();
        if (allowSameOriginPath && raw.startsWith('/') && !raw.startsWith('//') && !raw.includes('\\')) {
          return new URL(raw, window.location.origin).href;
        }
        const separator = raw.indexOf('://');
        const authority = separator > 0 ? raw.slice(separator + 3) : '';
        if (!authority || authority.startsWith('/') || authority.startsWith('\\') || raw.includes('\\')) {
          return null;
        }

        const url = new URL(raw);
        if (protocols.indexOf(url.protocol) === -1 || url.username || url.password) {
          return null;
        }
        return url.href;
      } catch (_) {
        return null;
      }
    };

    const api = safeUrl(grid.dataset.api, ['https:']);
    const defaultImg = safeUrl(grid.dataset.defaultImg, ['https:'], true) || new URL('/images/moon.jpg', window.location.origin).href;
    if (!api) {
      status.style.display = 'none';
      empty.style.display = 'block';
      return;
    }

    const fetchCards = function () {
      return fetch(api, {
        mode: 'cors',
        credentials: 'omit',
        cache: 'no-store',
        referrerPolicy: 'no-referrer',
        headers: { Accept: 'application/json' }
      })
        .then(function (res) {
          if (!res.ok) {
            throw new Error('Card feed unavailable');
          }
          return res.json();
        })
        .then(function (data) {
          return Array.isArray(data && data.cards) ? data.cards : [];
        });
    };

    const buildCard = function (card) {
      const item = document.createElement('div');
      item.className = 'blog-grid-item';

      const cardWrap = document.createElement('div');
      cardWrap.className = 'xai-card';

      const link = document.createElement('a');
      link.className = 'xai-card-link';
      const targetUrl = safeUrl(card.target_url, ['https:']);
      if (targetUrl) {
        link.href = targetUrl;
        link.target = '_blank';
        link.rel = 'noopener noreferrer';
      }

      const imgWrap = document.createElement('div');
      imgWrap.className = 'img-wrap';

      const imgContainer = document.createElement('div');
      imgContainer.className = 'img-container';

      const img = document.createElement('img');
      img.className = 'img-main';
      img.loading = 'lazy';
      img.decoding = 'async';
      img.referrerPolicy = 'no-referrer';
      img.src = safeUrl(card.image_url, ['https:']) || defaultImg;
      img.alt = card.title || 'XAI Card';

      imgContainer.appendChild(img);
      imgWrap.appendChild(imgContainer);

      const body = document.createElement('div');
      body.className = 'content';

      const inner = document.createElement('div');
      inner.className = 'content-inner';

      const title = document.createElement('div');
      title.className = 'title';
      title.textContent = card.title || '';

      const desc = document.createElement('div');
      desc.className = 'desc';
      desc.textContent = card.description || '';

      inner.appendChild(title);
      inner.appendChild(desc);
      body.appendChild(inner);

      link.appendChild(imgWrap);
      link.appendChild(body);
      cardWrap.appendChild(link);
      item.appendChild(cardWrap);
      return item;
    };

    fetchCards()
      .then(function (cards) {
        const visibleCards = cards.filter(function (card) {
          return card && String(card.title || '').trim();
        });

        status.style.display = 'none';
        if (!visibleCards.length) {
          empty.style.display = 'block';
          return;
        }

        const fragment = document.createDocumentFragment();
        visibleCards.forEach(function (card) {
          fragment.appendChild(buildCard(card));
        });
        grid.textContent = '';
        grid.appendChild(fragment);
      })
      .catch(function () {
        empty.style.display = 'none';
        status.textContent = status.dataset.error || 'Failed to load ads. Please try again later.';
        status.style.display = 'block';
      });
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', initWall);
  } else {
    initWall();
  }
})();
