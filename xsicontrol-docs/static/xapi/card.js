(function() {
    'use strict';

    if (window.XaiCardLoaded) return;
    window.XaiCardLoaded = true;

    const isMini = window.XaiCardConfig?.mode === 'mini';
    const defaultConfig = {
        mode: 'full',
        api: 'https://api.xabcstack.com/x-card/pk-XvslQZdpHzWMZM9wYMeYZ9AEJTLTO',
        position: {
            top: isMini ? '240px' : '120px',
            right: '5px'
        },
        rotateInterval: 3000,
        cycleRounds: 2,
        maxCard: 8192,
        random: false
    };
    const userConfig = window.XaiCardConfig || {};
    const config = {
        ...defaultConfig,
        ...userConfig,
        position: {
            ...defaultConfig.position,
            ...(userConfig.position || {})
        }
    };
    const positionSide = config.position.left != null ? 'left' : 'right';
    const positionOppositeSide = positionSide === 'left' ? 'right' : 'left';
    const positionValue = positionSide === 'left'
        ? (config.position.left ?? '5px')
        : (config.position.right ?? '5px');
    const mobilePositionValue = positionSide === 'left'
        ? (config.position.mobileLeft ?? config.position.left ?? '5px')
        : (config.position.mobileRight ?? config.position.right ?? '5px');
    const slideOffset = positionSide === 'left' ? '-100px' : '100px';

    const style = document.createElement('style');
    style.textContent = `
        @keyframes xai-slideIn {
            from {
                opacity: 0;
                transform: translateX(${slideOffset});
            }
            to {
                opacity: 1;
                transform: translateX(0);
            }
        }

        @keyframes xai-slideOut {
            from {
                opacity: 1;
                transform: translateX(0);
            }
            to {
                opacity: 0;
                transform: translateX(${slideOffset});
            }
        }

        @keyframes xai-breathe {
            0%, 100% { transform: scale(1); }
            50% { transform: scale(1.05); }
        }

        @keyframes xai-float {
            0%, 100% { transform: translateY(0px); }
            50% { transform: translateY(-10px); }
        }

        ${!isMini ? `
        @keyframes xai-shimmer {
            0% {
                background-position: -200% 0;
            }
            100% {
                background-position: 200% 0;
            }
        }` : ''}

        .xai-card {
            position: fixed;
            top: ${config.position.top};
            ${positionSide}: ${positionValue};
            ${positionOppositeSide}: auto;
            width: ${isMini ? '120px' : '300px'};
            max-width: ${isMini ? 'calc(50vw - 20px)' : 'calc(100vw - 40px)'};
            max-height: ${isMini ? '194px' : 'calc(100vh - 150px)'};
            background: rgba(255, 255, 255, 0.7);
            border: 1px solid rgba(255, 255, 255, 0.3);
            box-shadow: 0 8px 32px rgba(0, 0, 0, 0.06);
            backdrop-filter: blur(20px);
            z-index: 999;
            font-family: -apple-system, BlinkMacSystemFont, sans-serif;
            overflow: hidden;
            border-radius: 0px;
            display: flex;
            flex-direction: column;
            cursor: pointer;
            opacity: 0;
            transform: translateX(${slideOffset});
            pointer-events: none;
            transition: transform 0.4s cubic-bezier(0.4, 0, 0.2, 1), box-shadow 0.4s ease;
        }

        .xai-card.show {
            animation: xai-slideIn 0.8s cubic-bezier(0.34, 1.56, 0.64, 1) forwards;
            pointer-events: auto;
        }

        .xai-card.hiding {
            animation: xai-slideOut 0.6s cubic-bezier(0.4, 0, 0.2, 1) forwards;
            pointer-events: none;
        }

        .xai-card.show:hover {
            transform: translateY(-2px);
            box-shadow: 0 12px 40px rgba(0, 0, 0, 0.1);
        }

        ${!isMini ? `
        .xai-card::before {
            content: '';
            position: absolute;
            top: 0;
            left: -100%;
            width: 100%;
            height: 100%;
            background: linear-gradient(
                90deg,
                transparent,
                rgba(255, 255, 255, 0.2),
                transparent
            );
            transition: left 0.8s ease;
            pointer-events: none;
        }

        .xai-card.show:hover::before {
            left: 100%;
        }` : ''}

        .xai-card-link {
            text-decoration: none;
            color: inherit;
            display: flex;
            flex-direction: column;
            flex: 1;
        }

        .xai-card .img-wrap {
            width: 100%;
            ${isMini ? 'height: 74px;' : 'aspect-ratio: 1.618 / 1;'}
            background: rgba(0, 0, 0, 0.03);
            overflow: hidden;
            position: relative;
        }

        .xai-card .img-container {
            position: relative;
            width: 100%;
            height: 100%;
            animation: xai-breathe 4s ease-in-out infinite;
        }

        .xai-card .img-main {
            width: 100%;
            height: 100%;
            object-fit: cover;
            transition: transform 0.6s cubic-bezier(0.4, 0, 0.2, 1), opacity 0.8s ease;
        }

        .xai-card.show:hover .img-main {
            transform: scale(1.08) rotate(1deg);
        }

        .xai-card.show:hover .img-container {
            animation: xai-float 3s ease-in-out infinite;
        }

        .xai-card .content {
            padding: ${isMini ? '8px' : '20px'};
            flex: 1;
            background: rgba(255, 255, 255, 0.5);
            position: relative;
            overflow: ${isMini ? 'hidden' : 'auto'};
        }

        .xai-card .content-inner {
            transition: opacity 0.6s ease, transform 0.6s ease;
        }

        .xai-card.switching .content-inner {
            opacity: 0;
            transform: translateY(10px);
        }

        .xai-card .title {
            font-weight: 600;
            font-size: ${isMini ? '12px' : '16px'};
            margin-bottom: ${isMini ? '0px' : '6px'};
            color: #1a202c;
            line-height: 1.3;
        }

        ${!isMini ? `
        .xai-card .desc {
            color: rgba(0, 0, 0, 0.65);
            font-size: 13px;
            line-height: 1.618;
        }

        .xai-card .progress-bar {
            position: absolute;
            bottom: 0;
            left: 0;
            right: 0;
            height: 2px;
            background: rgba(0, 0, 0, 0.05);
        }

        .xai-card .progress-fill {
            height: 100%;
            background: linear-gradient(90deg, #48bb78, #68d391);
            transition: width linear;
            width: 0%;
            position: relative;
        }

        .xai-card .progress-fill::after {
            content: '';
            position: absolute;
            top: 0;
            left: 0;
            right: 0;
            bottom: 0;
            background: linear-gradient(
                90deg,
                transparent,
                rgba(255, 255, 255, 0.5),
                transparent
            );
            animation: xai-shimmer 2s infinite;
        }

        @media(max-width: 768px) {
            .xai-card {
                top: ${config.position.mobileTop || '240px'};
                ${positionSide}: ${mobilePositionValue};
                ${positionOppositeSide}: auto;
                width: 120px;
                max-width: calc(50vw - 20px);
                max-height: 194px;
            }
            .xai-card .img-wrap {
                height: 74px;
            }
            .xai-card .content {
                padding: 8px;
                overflow: hidden !important;
            }
            .xai-card .title {
                font-size: 12px;
                margin-bottom: 0px;
            }
            .xai-card .desc {
                display: none;
            }
            .xai-card .progress-bar {
                display: none;
            }
        }` : ''}

        @media (prefers-color-scheme: dark) {
            .xai-card {
                background: rgba(26, 32, 44, 0.7);
                border-color: rgba(255, 255, 255, 0.1);
            }
            .xai-card .content {
                background: rgba(0, 0, 0, 0.3);
            }
            .xai-card .title {
                color: #e2e8f0;
            }
            ${!isMini ? `
            .xai-card .desc {
                color: rgba(226, 232, 240, 0.7);
            }
            .xai-card .progress-bar {
                background: rgba(255, 255, 255, 0.05);
            }` : ''}
        }
    `;
    document.head.appendChild(style);

    const container = document.createElement('div');
    container.id = 'xai-card';
    container.className = 'xai-card';

    if (isMini) {
        container.innerHTML = `
            <a id="xai-card-link" class="xai-card-link" href="" target="_blank">
                <div class="img-wrap">
                    <div class="img-container">
                        <img id="xai-card-img" class="img-main" src="" alt="">
                    </div>
                </div>
                <div class="content">
                    <div class="content-inner">
                        <div id="xai-card-title" class="title"></div>
                    </div>
                </div>
            </a>
        `;
    } else {
        container.innerHTML = `
            <a id="xai-card-link" class="xai-card-link" href="" target="_blank">
                <div class="img-wrap">
                    <div class="img-container">
                        <img id="xai-card-img" class="img-main" src="" alt="">
                    </div>
                </div>
                <div class="content">
                    <div class="content-inner">
                        <div id="xai-card-title" class="title"></div>
                        <div id="xai-card-desc" class="desc"></div>
                    </div>
                    <div class="progress-bar">
                        <div id="xai-card-progress" class="progress-fill"></div>
                    </div>
                </div>
            </a>
        `;
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }

    function init() {
        document.body.appendChild(container);

        const elements = {
            link: container.querySelector('#xai-card-link'),
            img: container.querySelector('#xai-card-img'),
            title: container.querySelector('#xai-card-title'),
            desc: !isMini ? container.querySelector('#xai-card-desc') : null,
            progress: !isMini ? container.querySelector('#xai-card-progress') : null
        };

        let cards = [],
            playQueue = [],
            queueIndex = 0,
            rotateTimer = null,
            imageCache = {};

        function preloadImage(url) {
            if (url && !imageCache[url]) {
                const img = new Image();
                img.src = url;
                imageCache[url] = true;
            }
        }

        function updateCard(i, interval) {
            if (!cards.length) return;

            const c = cards[i];
            container.classList.add('switching');

            setTimeout(() => {
                if (elements.img) {
                    elements.img.src = c.image_url || 'https://xabcstack.com/images/moon.jpg';
                }
                if (elements.link) elements.link.href = c.link;
                if (elements.title) elements.title.textContent = c.title;

                if (!isMini && elements.desc && window.innerWidth > 768) {
                    elements.desc.innerHTML = c.content;
                }

                setTimeout(() => {
                    container.classList.remove('switching');
                }, 100);

                if (!isMini && elements.progress) {
                    const percentage = ((queueIndex + 1) / playQueue.length) * 100;
                    elements.progress.style.transition = `width ${interval || config.rotateInterval}ms linear`;
                    elements.progress.style.width = `${percentage}%`;

                    const nextIdx = (i + 1) % cards.length;
                    if (cards[nextIdx]) {
                        preloadImage(cards[nextIdx].image_url);
                    }
                }
            }, 400);
        }

        function createPlayQueue() {
            if (!cards.length) return [];

            let queue = [];
            for (let round = 0; round < config.cycleRounds; round++) {
                let indices = Array.from({length: cards.length}, (_, i) => i);

                if (config.random) {
                    for (let i = indices.length - 1; i > 0; i--) {
                        const j = Math.floor(Math.random() * (i + 1));
                        [indices[i], indices[j]] = [indices[j], indices[i]];
                    }
                }

                queue = queue.concat(indices);
            }
            return queue;
        }

        function startRotate() {
            if (rotateTimer) clearTimeout(rotateTimer);
            if (!playQueue.length) return;

            const scheduleNext = () => {
                rotateTimer = setTimeout(() => {
                    queueIndex++;

                    if (queueIndex >= playQueue.length) {
                        hideCard();
                        return;
                    }

                    updateCard(playQueue[queueIndex], config.rotateInterval);
                    scheduleNext();
                }, config.rotateInterval);
            };

            scheduleNext();
        }

        function showCard() {
            playQueue = createPlayQueue();
            queueIndex = 0;

            if (!isMini && elements.progress) {
                elements.progress.style.width = '0%';
            }

            if (playQueue.length > 0) {
                container.classList.remove('hiding');
                updateCard(playQueue[0], config.rotateInterval);
                container.classList.add('show');
                setTimeout(() => {
                    startRotate();
                }, 800);
            }
        }

        function hideCard() {
            clearTimeout(rotateTimer);
            container.classList.remove('show');
            container.classList.add('hiding');

            setTimeout(() => {
                container.classList.remove('hiding');
                if (!isMini && elements.progress) {
                    elements.progress.style.width = '0%';
                }
            }, 600);
        }

        fetch(config.api)
            .then(res => res.json())
            .then(data => {
                if (!data.success || !data.cards?.length) return;

                cards = data.cards
                    .sort((a, b) =>
                        (b.active - a.active) ||
                        (b.priority - a.priority) ||
                        (new Date(b.created_at) - new Date(a.created_at))
                    )
                    .slice(0, config.maxCard);

                cards.slice(0, 3).forEach(card => {
                    if (card.image_url) preloadImage(card.image_url);
                });

                setTimeout(showCard, 500);
            })
            .catch(() => {});

        container.addEventListener('mouseenter', () => clearTimeout(rotateTimer));
        container.addEventListener('mouseleave', () => {
            if (container.classList.contains('show') && !container.classList.contains('hiding')) {
                startRotate();
            }
        });

        window.XaiCard = {
            show: showCard,
            hide: hideCard
        };
    }
})();
