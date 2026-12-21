# Hugging Face Docker Space —— 只跑信令服务器 controlnet signal
# HF 把 443 转发到容器 7860，所以监听 :7860
FROM golang:1.23-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 GOOS=linux go build -o /signal .

FROM alpine:3.20
RUN apk --no-cache add ca-certificates
COPY --from=builder /signal /signal
EXPOSE 7860
# token 通过 HF Space 的环境变量 VNET_TOKEN 设置（Settings -> Variables and secrets）
ENV VNET_TOKEN=""
CMD ["/signal", "signal", "-addr", ":7860", "-relay"]
