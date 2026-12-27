FROM node:22-alpine AS ui
WORKDIR /app/ui
COPY ui/package*.json ./
RUN npm ci --no-audit --no-fund
COPY ui/ .
RUN npm run build

FROM golang:1.26-alpine AS build
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY ui/*.go ui/
COPY --from=ui /app/ui/dist ui/dist
RUN CGO_ENABLED=0 go build -tags embedui -buildvcs=false -trimpath -o /evalcircuit ./cmd/evalcircuit

FROM alpine:3.22
RUN apk add --no-cache ca-certificates && adduser -D -u 10001 eval
WORKDIR /app
COPY --from=build /evalcircuit /usr/local/bin/evalcircuit
COPY --from=ui /app/ui/dist /app/ui/dist
COPY examples/ /app/examples/
USER eval
EXPOSE 8080
ENTRYPOINT ["evalcircuit"]
CMD ["validate", "--config", "examples/orders.json"]
