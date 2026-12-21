FROM python:3.11-slim-bookworm
RUN mkdir -p /events /data && chown 10001:10001 /events /data && chmod 700 /events /data
COPY collector.py /app/collector.py
USER 10001:10001
ENTRYPOINT ["python","-Bu","/app/collector.py"]
