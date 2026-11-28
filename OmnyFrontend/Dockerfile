FROM node:22.22.0-alpine AS build
WORKDIR /app
COPY .nvmrc .npmrc package.json package-lock.json ./
RUN node --version && npm --version && test "$(node -p process.versions.node)" = "$(cat .nvmrc)" && npm ci
COPY . .
RUN npm run lint && npm test && npm run build

FROM nginx:alpine
COPY --from=build /app/dist /usr/share/nginx/html
COPY nginx.conf /etc/nginx/conf.d/default.conf
EXPOSE 80
