FROM docker.1ms.run/library/python:3.12-slim-bookworm@sha256:935c3c5b12357a7e10caa9c1e6ca5692344d97cf229832ef584be2cec9fc03df

ARG PIP_INDEX_URL=https://pypi.org/simple
ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    TRAINING_ALLOW_NETWORK=false \
    TRAINING_PRETRAINED_DIR=/var/lib/aimodel/training/pretrained \
    YOLO_CONFIG_DIR=/tmp/ultralytics

RUN apt-get update && apt-get install -y --no-install-recommends libgl1 libglib2.0-0 && rm -rf /var/lib/apt/lists/*
RUN groupadd --system --gid 10001 aimodel && useradd --system --uid 10001 --gid 10001 --home-dir /nonexistent --shell /usr/sbin/nologin aimodel
WORKDIR /opt/aimodel
COPY requirements.txt ./
RUN pip install --no-cache-dir --index-url "$PIP_INDEX_URL" -r requirements.txt
COPY entrypoint.py ./
RUN mkdir -p /var/lib/aimodel/training && chown -R 10001:10001 /opt/aimodel /var/lib/aimodel/training
USER 10001:10001
ENTRYPOINT ["python", "/opt/aimodel/entrypoint.py"]
