FROM node:22.22.0-alpine AS build
WORKDIR /app
COPY .nvmrc .npmrc package.json package-lock.json ./
RUN node --version && npm --version && test "$(node -p process.versions.node)" = "$(cat .nvmrc)" && npm ci
COPY . .
RUN npm run lint && npm test && npm run build

FROM nginx:alpine
COPY --from=build /app/dist /usr/share/nginx/html
ENV NGINX_ENTRYPOINT_LOCAL_RESOLVERS=1 OMNY_SERVER_ADDRESS=omny-server:8080 OMNY_LOGS_ADDRESS=""
COPY --chmod=755 15-logs.envsh /docker-entrypoint.d/15-logs.envsh
COPY nginx.conf /etc/nginx/templates/default.conf.template
EXPOSE 80
