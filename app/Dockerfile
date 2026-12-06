# syntax=docker/dockerfile:1
FROM node:22-alpine AS webui
WORKDIR /src
COPY webui/package.json webui/package-lock.json webui/.npmrc ./webui/
RUN cd webui && NODE_ENV=development npm ci --include=dev --no-audit --no-fund
COPY webui ./webui
RUN cd webui && npm run build

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=webui /src/webui/dist ./webui/dist
RUN rm -rf app/webui/dist && mkdir -p app/webui/dist \
    && cp -R webui/dist/. app/webui/dist/ \
    && CGO_ENABLED=0 go build -tags appassets -trimpath \
       -ldflags "-s -w -X main.version=docker" -o /out/app ./app

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/app /app
ENV ACP_PROD_LISTEN=0.0.0.0:8080 \
    ACP_PROD_DB=/data/acp.db \
    ACP_PROD_OBJECT_ROOT=/data/objects
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["/app"]
CMD ["serve"]
