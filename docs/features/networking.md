# 网络与路由

CLICD 提供 NAT4 端口映射、随机可用端口、公网 IPv4 分配、IPv6 状态检查和 IPv6 分配能力。创建容器时可以只分配 NAT、只分配公网 IPv4、只分配 IPv6，或按需混合使用。

## NAT4

NAT4 用于把宿主机端口转发到容器内部端口。典型用途：

- 转发 SSH。
- 暴露 Web 服务。
- 给子用户分配固定外部端口。

端口映射包含：

| 字段 | 说明 |
| --- | --- |
| 名称 | 用于识别用途，例如 `ssh`、`web`。 |
| 协议 | `tcp` 或 `udp`。 |
| 外部端口 | 宿主机对外监听端口。 |
| 内部端口 | 容器内部服务端口。 |

批量创建 LXC NAT4 容器时，可以在「网络配置」开启「连续内网 IPv4」，并填写可选的首选起始地址。服务器在任务排队前按容器顺序预留一段连续地址。若起点后的地址被占用，会顺延到下一段完整空闲区间，并在提交结果中列出遇到的冲突。

该功能使用 `lxcbr0` 的 dnsmasq 固定租约。CLICD 安装器会配置租约文件。升级后如果已有容器运行，`lxc-net` 会在维护窗口重启后加载新配置。自行配置 DHCP 的宿主可在该桥的 dnsmasq 配置中加入 `dhcp-hostsfile=/etc/dnsmasq.d-available/clicd-lxc.hosts`，并重启对应的 DHCP 服务。

## IPv6

IPv6 分配要求宿主机本身拥有可路由 IPv6 地址段，并且系统路由、邻居发现或代理策略配置正确。

```http
GET /api/v1/ipv6/status
POST /api/v1/containers/{id}/ipv6
```

如果宿主机没有公网 IPv6 或上游没有正确路由，面板中分配出的地址也无法从公网访问。

### LXC 如何选择 IPv6 地址

管理员可在「设置」→「IPv6 NAT」或「路由管理」→「LXC IPv6 NAT」启用宿主机的 IPv6 NAT。单个或批量创建 LXC 时，在「网络配置」中选择是否分配独立公网 IPv6 即可，无需编辑 YAML 或设置环境变量。

| 创建时的选择 | 容器的网络行为 |
| --- | --- |
| 不勾选独立公网 IPv6（默认） | 宿主机已启用 IPv6 NAT 且网络可用时，普通 `lxcbr0` 容器自动获得 ULA 内网地址，共享宿主机的公网 IPv6 出站。入站服务使用端口映射。 |
| 勾选独立公网 IPv6 | 宿主机须有可分配的公网前缀。选择「自动分配」或「手动指定」地址后，公网入站和出站都直接使用容器地址。即使连通性探测失败，也不会自动改用 NAT66。 |

如果上游没有路由该前缀，或禁止使用分配的源地址，独立 IPv6 可能无法连通。若宿主机仅有一个公网 `/128`，可启用 IPv6 NAT 共享该地址。

已有容器同时配置了 ULA 和公网 IPv6 时，CLICD 会保留 ULA 及其端口映射。删除最后一个公网 IPv6 后，若宿主机的 IPv6 NAT 仍启用且可用，容器会恢复使用 IPv6 NAT。

升级后，CLICD 会清理与旧版规则完全匹配的 `MASQUERADE` 规则，即源地址为该容器的公网 IPv6 `/128`、出口为对应上联网卡的规则。其他规则保留。验证出站地址时请发起新的 IPv6 连接。

### KVM 公网 IPv6 出站

默认仍使用宿主机 IPv6 出站。若上游支持路由并放行分配给 KVM 虚拟机的独立公网 IPv6，可为 `clicd` 服务设置 `CLICD_KVM_IPV6_NAT66=0`，以保留虚拟机的源地址。该设置对宿主机上的 KVM 虚拟机生效，不影响 IPv4 或 LXC NAT；留空或设为 `1` 则保留原行为。

使用 systemd 时：

1. 在 drop-in 的 `[Service]` 段添加 `Environment=CLICD_KVM_IPV6_NAT66=0`。
2. 如果 `/etc/clicd/network.env` 存在，检查里面是否有冲突的 `CLICD_KVM_IPV6_NAT66` 设置。服务通过 `EnvironmentFile=` 读取该文件，其中的值优先于 drop-in 里的 `Environment=`。只移除冲突的这一项，保留其他设置不变。
3. 先执行 `sudo systemctl daemon-reload`，再执行 `sudo systemctl restart clicd`。

已有宿主机切换到路由模式后，用 `ip6tables -t nat -S POSTROUTING` 检查规则。旧的 `MASQUERADE` 规则没有归属标记，可能是管理员配置的，因此在路由模式下 CLICD 不会自动删除。请只移除已确认不再需要的对应虚拟机规则，并同步检查是否有持久化防火墙配置会恢复它们。已有连接可能继续使用旧映射，验证时请发起新的 IPv6 连接。

设置值首尾的空白会被忽略。非空但无效的值会在 CLICD 日志中告警一次，并保持 NAT66 启用。

## IPv6 NAT（NAT66）

IPv6 NAT 默认关闭。管理员可设置 ULA `/64` 子网和上联网卡。自动分配 ULA 仅适用于普通 `lxcbr0` 上未选择独立公网 IPv6 的 LXC 容器，不适用于 KVM 或其他自定义网桥。

ULA 不能直接从公网访问。入站服务使用 `[宿主机 IPv6]:外部端口 → [容器 ULA]:内部端口` 映射。

映射默认同步 IPv4 配置，IPv6 侧只读。管理员关闭同步时，会把当前映射保存为独立 IPv6 映射，之后可单独新增、编辑和删除，并受端口配额限制；未单独指定配额时继承 IPv4 配额。端口或地址冲突会返回错误，不会覆盖其他容器的映射。

```http
GET /api/v1/ipv6/nat
PUT /api/v1/ipv6/nat
GET /api/v1/containers/{id}/ipv6-port-mappings
POST /api/v1/containers/{id}/ipv6-port-mappings
PUT /api/v1/containers/{id}/ipv6-port-mappings/{index}
DELETE /api/v1/containers/{id}/ipv6-port-mappings/{index}
PUT /api/v1/containers/{id}/ipv6-nat-sync
```

全局设置仅限管理员。容器映射接口要求 `container:network` 权限及对应容器授权；同步开关接收 `{"enabled":true}` 或 `{"enabled":false}`。`{index}` 从零开始，现有 IPv4 接口和旧模块的索引语义保持不变；同步模式下，IPv4 映射更新也会反映到 IPv6。

## 公网 IPv4

公网 IPv4 分配会从主机检测到的可用公网 IPv4 中选择地址，或使用 API 指定的 `public_ipv4s`。创建容器时可使用：

| 字段 | 说明 |
| --- | --- |
| `assign_nat` | 是否启用 NAT 端口映射。 |
| `assign_ipv4` | 是否分配公网 IPv4。 |
| `ipv4_count` | 自动分配公网 IPv4 数量。 |
| `public_ipv4s` | 指定公网 IPv4 地址列表。 |
| `assign_ipv6` | 设为 `true` 申请独立公网 IPv6。 |
| `ipv6_count` | 自动分配的公网 IPv6 地址数量。 |
| `ipv6_addresses` | 手动指定的公网 IPv6 地址列表。 |

公网地址池相关接口：

```http
GET /api/v1/routing
PUT /api/v1/routing
POST /api/v1/routing/ipv4-scan
```

## 路由状态

```http
GET /api/v1/routing
```

该接口用于查看 NAT、IPv6、端口容量等运行时状态。
