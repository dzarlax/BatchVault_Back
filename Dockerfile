# Используем официальный образ Golang для сборки
FROM golang:1.25.10-alpine AS builder

# Устанавливаем рабочую директорию внутри контейнера
WORKDIR /app

# Копируем файлы go.mod и go.sum для установки зависимостей
COPY go.mod go.sum ./

# Устанавливаем зависимости
RUN go mod download

# Копируем все файлы в рабочую директорию контейнера
COPY . .

# Собираем бинарник Go-приложения
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o JerkyVaultBackend

# Создаем минимальный образ с бинарным файлом
FROM alpine:latest

WORKDIR /root/

# Копируем бинарник из предыдущего шага
COPY --from=builder /app/JerkyVaultBackend .

# Добавляем права на выполнение
RUN chmod +x ./JerkyVaultBackend

# Internal MCP listener, active only when MCP_* is configured
EXPOSE 8081

# Запускаем приложение
CMD ["./JerkyVaultBackend"]
