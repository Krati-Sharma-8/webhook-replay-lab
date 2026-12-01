FROM node:22-alpine AS ui
WORKDIR /build
COPY web/package*.json ./
RUN npm ci
COPY web/ .
RUN npm run build

FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY sql ./sql
RUN CGO_ENABLED=0 go build -trimpath -o /lab .

FROM alpine:3.22
RUN adduser -D -u 10001 lab
WORKDIR /app
COPY --from=build /lab /app/lab
COPY --from=ui /build/dist /app/web/dist
USER lab
EXPOSE 8080
ENTRYPOINT ["/app/lab"]
CMD ["web"]
