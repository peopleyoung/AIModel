# 独立 CPU/GPU 训练 Worker

该部署包只连接平台训练控制面，不引用主平台 Compose 文件。Worker 容器可以访问专用训练主机的 Docker socket，用于创建带平台标签的训练子容器。只有 Worker 容器挂载 Docker socket，训练子容器不挂载 Docker socket，并且只获得缓存和预训练权重的只读挂载、当前作业 view 的只读挂载以及当前作业 output 的读写挂载。节点会自动探测 NVIDIA GPU，未检测到 GPU 时进入 CPU 模式。

## 局域网单机部署

1. 在专用训练 Docker 主机安装 Docker，并确认 SSH 用户可以执行 `docker info`。GPU 主机可额外安装 NVIDIA Container Toolkit，CPU 主机无需安装 NVIDIA 驱动。
2. 创建只供 Worker 使用的宿主机目录，预留缓存、数据集和输出空间，并执行 `chown -R 10001:10001 ${TRAINING_HOST_DATA_DIR}`，使 Worker 与训练子容器的固定 UID/GID 都能按最小权限访问。
3. 从 `.env.worker.example` 复制 `.env.worker`，填写平台主机名、注册得到的 Worker ID、当前 generation、节点令牌和摘要固定的两个镜像。`PLATFORM_BASE_URL` 使用 `http://<platform-host>:23000` 形式的局域网平台地址。
4. 将离线预训练权重和 `PRETRAINED_WEIGHTS_MANIFEST.json` 放入 `${TRAINING_HOST_DATA_DIR}/pretrained`。清单的容器路径固定为 `/var/lib/aimodel/training/pretrained/PRETRAINED_WEIGHTS_MANIFEST.json`，其中每个文件名和 SHA-256 都必须匹配，校验失败时不会启动训练。训练镜像的 PyTorch CUDA 轮子版本在 `training-image/requirements.txt` 中固定，部署时应使用已经在内网镜像仓库准备好的摘要镜像。
5. 创建空的 `worker-config` 目录后运行 `docker compose -f docker-compose.worker.yml config` 检查变量，再运行 `docker compose -f docker-compose.worker.yml up -d`。
6. 在平台设置中确认节点心跳为 active。GPU 节点按分配的 GPU UUID 隔离任务，CPU 节点按 `TRAINING_MAX_PARALLEL_JOBS` 限制并发任务。

## CPU 训练

- CPU 节点无需 NVIDIA 驱动或 NVIDIA Container Toolkit，Worker 会自动登记 CPU 类型和可用逻辑核数。
- 训练提案可选择 CPU，并设置每个作业使用的核数。默认 4 核，范围 1–64。节点核数不足或剩余核数不足时，作业会留在队列中等待。
- CPU 训练容器会使用 `--device cpu`，并按配方设置 Docker CPU 配额和 PyTorch 线程数。每个节点同时运行的作业仍受 `TRAINING_MAX_PARALLEL_JOBS` 限制。
- CPU 训练耗时通常明显长于 GPU。首次验证建议使用 `yolo11n` 或 `yolov8n`、较小输入尺寸和较少 epoch，再逐步增加训练规模。

## 运维边界

- Worker 节点令牌只允许专用训练节点使用，不能写入镜像、Git、日志或聊天消息。平台生成的新 generation 会立即使旧令牌失效。
- 令牌轮换时先在平台生成新令牌，排空节点上的活动作业，更新 `.env.worker` 后重启 Worker。租约中的作业由旧 Worker 继续完成或按取消流程回收。
- 排空使用平台的 drain 操作。排空只阻止新 Claim，等待活动作业上传或取消确认后再维护主机。
- 吊销令牌会使控制面拒绝旧 Worker 的心跳、租约和终态上报。Worker 收到 `lease_lost` 后立即停止子容器，等待 30 秒后强制杀死并删除容器。
- 该包需要 Docker socket，因此只应运行在隔离的训练主机上。推荐 rootless Docker socket 或受限 socket proxy，并限制可操作的容器标签。平台网络、主机根目录、宿主机 daemon 和其他业务容器不属于 Worker 的运维范围。
- 非 root Worker 进程需要 Docker socket 所属组权限。Compose 默认使用 `DOCKER_GID=999`，部署前应以 `stat -c '%g' /var/run/docker.sock` 查询宿主机实际组 ID 并写入 `.env.worker`。若使用 rootless Docker，应改为 rootless socket 的组权限配置。
- Worker 默认 `TRAINING_ALLOW_NETWORK=false`。镜像、权重和 Python 依赖应在受控环境离线准备，运行时不会静默下载模型或包。
