# syntax=docker/dockerfile:1.7
FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download || true
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags='-s -w' -o /out/caller ./

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/caller /caller
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/caller"]
