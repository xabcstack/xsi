# Build from the repository root: docker build -f pages/Dockerfile .
FROM nginx:alpine

RUN apk add --no-cache jq

RUN mkdir -p /usr/share/nginx/html/admin /usr/share/nginx/html/manage

COPY LICENSE COPYRIGHT NOTICE SUPPORTERS.md OPEN-SOURCE-CHARTER.md TRADEMARKS.md DISTRIBUTION.md THIRD-PARTY-NOTICES.md /usr/share/licenses/xsi/

WORKDIR /usr/share/nginx/html/admin
COPY pages/admin/apple-touch-icon.png .
COPY pages/admin/apple-touch-icon-precomposed.png .
COPY pages/admin/favicon.ico .
COPY pages/admin/index.html .
COPY pages/admin/script.js .
COPY pages/admin/assets ./assets
COPY pages/admin/en ./en

WORKDIR /usr/share/nginx/html/manage
COPY pages/manage/apple-touch-icon.png .
COPY pages/manage/apple-touch-icon-precomposed.png .
COPY pages/manage/favicon.ico .
COPY pages/manage/index.html .
COPY pages/manage/script.js .
COPY pages/manage/assets ./assets
COPY pages/manage/en ./en

COPY pages/nginx.conf /etc/nginx/nginx.conf

COPY pages/docker-entrypoint.sh /docker-entrypoint.sh
RUN chmod +x /docker-entrypoint.sh

EXPOSE 8080 8081

ENTRYPOINT ["/docker-entrypoint.sh"]
CMD ["nginx", "-g", "daemon off;"]
