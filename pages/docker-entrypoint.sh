#!/bin/sh

set -eu

html_root=${HTML_ROOT:-/usr/share/nginx/html}

render_config() {
    target=$1
    jq -n -r \
        --arg XAI_API "${XAI_API:-}" \
        --arg XAI_ADMIN "${XAI_ADMIN:-}" \
        --arg XAI_MANAGE "${XAI_MANAGE:-}" \
        --arg XPAY_API "${XPAY_API:-}" \
        --arg XAI_CARD_API "${XAI_CARD_API:-}" \
        --arg XAI_BROADCAST "${XAI_BROADCAST:-}" \
        --arg SUPPORT_QR_URL "${SUPPORT_QR_URL:-}" \
        --arg XABC_SUPPORTER_ID "${XABC_SUPPORTER_ID:-}" \
        --arg XABC_PROMOTIONS_ENABLED "${XABC_PROMOTIONS_ENABLED:-true}" \
        --arg BRAND_NAME "${BRAND_NAME-XSI}" \
        --arg XAI_PLATFORM_MODE "${XAI_PLATFORM_MODE:-}" \
        --arg XAI_HIDE_MODEL_PRICING "${XAI_HIDE_MODEL_PRICING:-}" \
        --arg XAI_HIDE_CARD "${XAI_HIDE_CARD:-}" \
        --arg XAI_REFERRAL_REWARD_RATE "${XAI_REFERRAL_REWARD_RATE:-}" \
        '"window.RUNTIME_CONFIG = " + ({
            XAI_API: $XAI_API,
            XAI_ADMIN: $XAI_ADMIN,
            XAI_MANAGE: $XAI_MANAGE,
            XPAY_API: $XPAY_API,
            XAI_CARD_API: $XAI_CARD_API,
            XAI_BROADCAST: $XAI_BROADCAST,
            SUPPORT_QR_URL: $SUPPORT_QR_URL,
            XABC_SUPPORTER_ID: $XABC_SUPPORTER_ID,
            XABC_PROMOTIONS_ENABLED: $XABC_PROMOTIONS_ENABLED,
            BRAND_NAME: $BRAND_NAME,
            XAI_PLATFORM_MODE: $XAI_PLATFORM_MODE,
            XAI_HIDE_MODEL_PRICING: $XAI_HIDE_MODEL_PRICING,
            XAI_HIDE_CARD: $XAI_HIDE_CARD,
            XAI_REFERRAL_REWARD_RATE: $XAI_REFERRAL_REWARD_RATE
        } | tojson) + ";"' > "$target"
}

render_config "$html_root/admin/config.js"
render_config "$html_root/admin/en/config.js"
render_config "$html_root/manage/config.js"
render_config "$html_root/manage/en/config.js"

exec "$@"
