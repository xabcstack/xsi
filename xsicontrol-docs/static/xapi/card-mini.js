(function() {
    'use strict';

    if (window.XaiCardLoaded) return;
    window.XaiCardLoaded = true;

    const config = Object.assign({
        api: 'https://api.xabcstack.com/x-card/pk-XvslQZdpHzWMZM9wYMeYZ9AEJTLTO',
        position: { top: '240px', right: '5px' },
        rotateInterval: 5000,
        cycleRounds: 3,
        maxCard: 8192
    }, window.XaiCardConfig || {});

    const style = document.createElement('style');
    style.textContent = `
        @keyframes xai-slideIn {
            from {
                opacity: 0;
                transform: translateX(100px);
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
                transform: translateX(100px);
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

        .xai-card {
            position: fixed;
            top: ${config.position.top};
            right: ${config.position.right};
            width: 120px;
            max-width: calc(50vw - 20px);
            max-height: 194px;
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
            transform: translateX(100px);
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

        .xai-card-link {
            text-decoration: none;
            color: inherit;
            display: flex;
            flex-direction: column;
            flex: 1;
        }

        .xai-card .img-wrap {
            width: 100%;
            height: 74px;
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
            padding: 8px;
            flex: 1;
            background: rgba(255, 255, 255, 0.5);
            position: relative;
            overflow: hidden;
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
            font-size: 12px;
            margin-bottom: 0px;
            color: #1a202c;
            line-height: 1.3;
        }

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
        }
    `;
    document.head.appendChild(style);

    const container = document.createElement('div');
    container.id = 'xai-card';
    container.className = 'xai-card';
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

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }

    function init() {
        document.body.appendChild(container);

        let cards = [],
            idx = 0,
            rotateTimer = null,
            roundCount = 0;

        function updateCard(i) {
            if (!cards.length) return;

            const c = cards[i];
            container.classList.add('switching');

            setTimeout(() => {
                document.getElementById('xai-card-img').src = c.image_url || 'https://xabcstack.com/images/moon.jpg';
                document.getElementById('xai-card-link').href = c.link;
                document.getElementById('xai-card-title').textContent = c.title;

                setTimeout(() => {
                    container.classList.remove('switching');
                }, 100);

                idx = i;
            }, 400);
        }

        function startRotate() {
            if (rotateTimer) clearTimeout(rotateTimer);
            if (!cards.length) return;

            const scheduleNext = () => {
                const isFirstOrLast = idx === 0 || idx === cards.length - 1;
                const interval = config.rotateInterval * (isFirstOrLast ? 3 : 1);

                rotateTimer = setTimeout(() => {
                    const nextIdx = (idx + 1) % cards.length;

                    if (nextIdx === 0) {
                        roundCount++;
                        if (roundCount >= config.cycleRounds) {
                            hideCard();
                            return;
                        }
                    }

                    updateCard(nextIdx);
                    scheduleNext();
                }, interval);
            };

            scheduleNext();
        }

        function showCard() {
            roundCount = 0;
            idx = 0;

            if (cards.length > 0) {
                container.classList.remove('hiding');
                updateCard(0);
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
