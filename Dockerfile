FROM golang:1.26-bookworm AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY main.go ./
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -o /out/kho-tai-lieu .

FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    poppler-utils \
    libreoffice-writer \
    libreoffice-calc \
    libreoffice-impress \
    fonts-dejavu \
    fonts-liberation \
    fonts-noto-core \
    && mkdir -p /etc/fonts/conf.d \
    && printf '<?xml version="1.0"?>\n<!DOCTYPE fontconfig SYSTEM "fonts.dtd">\n<fontconfig>\n  <alias>\n    <family>Times New Roman</family>\n    <prefer><family>Liberation Serif</family></prefer>\n  </alias>\n</fontconfig>\n' > /etc/fonts/conf.d/99-times-new-roman.conf \
    && fc-cache -f \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /app
COPY --from=builder /out/kho-tai-lieu /app/kho-tai-lieu

ENV DATA_DIR=/app/data
ENV SOFFICE_PATH=/usr/bin/soffice
ENV PORT=8080

RUN mkdir -p /app/data/uploads /app/data/previews

EXPOSE 8080
CMD ["/app/kho-tai-lieu"]
