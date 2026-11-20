FROM python:3.12-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY app.py .
COPY static ./static
ENV DATA_DIR=/data
VOLUME /data
EXPOSE 8080
# WebSocket ping every 2 min (instead of uvicorn's default 20 s) so the rover's LTE radio wakes up less often
CMD ["uvicorn", "app:app", "--host", "0.0.0.0", "--port", "8080", "--proxy-headers", "--forwarded-allow-ips", "*", "--ws-ping-interval", "120", "--ws-ping-timeout", "60"]
