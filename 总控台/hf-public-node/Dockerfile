# Hugging Face Docker Space —— 公共连接节点
# 一个 Space 同时提供：
#   /ws      controlnet 信令 + P2P 失败中继（不依赖打洞）
#   /vnet/ws vnet L2/L3 中继
# HF 只暴露 7860，内部由 proxy.go 复用端口。
FROM golang:1.23-alpine AS builder
WORKDIR /src
COPY go.mod ./
COPY proxy.go ./
COPY controlnet/ ./controlnet/
COPY vnet-server/ ./vnet-server/
RUN cd controlnet && CGO_ENABLED=0 go build -o /out/signal . && \
    cd ../vnet-server && CGO_ENABLED=0 go build -o /out/vnet-relay . && \
    cd .. && CGO_ENABLED=0 go build -o /out/proxy .

FROM alpine:3.20
RUN apk --no-cache add ca-certificates
COPY --from=builder /out/signal /app/signal
COPY --from=builder /out/vnet-relay /app/vnet-relay
COPY --from=builder /out/proxy /app/proxy
COPY start.sh /app/start.sh
RUN chmod +x /app/signal /app/vnet-relay /app/proxy /app/start.sh
EXPOSE 7860
ENV VNET_TOKEN=""
CMD ["/app/start.sh"]
