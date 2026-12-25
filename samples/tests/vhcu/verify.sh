#!/bin/sh
# Copyright (c) 2026 Hygon Information Technology Co., Ltd.
# SPDX-License-Identifier: Apache-2.0
# Direct entry: shell -> native Go coordinator -> independent HY/C/Go probes.
# No Python, pip or jq is called by this entry.
set -eu

usage() {
    cat <<'HELP'
用法：sh samples/tests/vhcu/verify.sh [选项]
检查 vHCU 的 HY 命令、C 接口、当前源码 Go API，并比对结果。默认只读。
无需 Python 或 jq；所有模式需要 Go，其他依赖按所选层检查。

  --test-hy                  只测 HY 命令
  --test-c                   只测底层 C 接口
  --test-go                  只测当前源码 Go API
  可任选一个、两个或三个参数；不传时默认全三层。多层自动比较对应字段。

  --device ID                 指定物理卡（写入测试必填）
  --output NEW_DIRECTORY      指定新的报告目录，不覆盖已有目录
  --verbose                   在终端展开逐项状态、接口和日志位置
  --hy-smi PATH               指定 hy-smi 路径
  --cc PATH                   C 编译器（默认 cc）
  --go PATH                   Go 编译器（默认 go）
  --timeout SECONDS           单次调用超时秒数（默认 15）
  --go-timeout SECONDS        Go Init 超时秒数（默认 330）
  --build-timeout SECONDS     C/Go 探针构建超时秒数（默认 180）
  --dynamic-tolerance VALUE   动态字段的严格绝对容差

写入测试：仅用于空闲、无既有 vHCU、由本轮独占管理的指定测试卡。
  --write-test --device ID    HY 和 Go 创建、更新、单个销毁临时 vHCU
  --all                       配合 --write-test，增加完整只读、启停和批量销毁测试
  写入模式不接受 --test-hy / --test-c / --test-go 选层参数。
  --cus N                    创建时 CU 数（默认 8）
  --memory-mib N             创建时显存 MiB（默认 1024）
  --update-cus N             更新 CU 数，-1 不变（默认 -1）
  --update-memory-mib N      更新显存 MiB，-1 不变（默认创建值的两倍）
  --encryption-test          配合 --all 额外切换并恢复全局加密状态

默认终端显示错误概括、测试执行表、结果比较表和退出码。
单层不做跨层比较；详细错误、原始状态码和日志位置保存在 report.md/report.json/raw/。
输出目录：<项目>/test-results/vhcu/<本轮唯一目录>/
退出码：0 检查结束（仍需看覆盖提示）；1 发现异常；2 参数错误或测试未完整完成。
HELP
}

go_tool=go
expect_go=false
for arg do
    if [ "$expect_go" = true ]; then
        go_tool=$arg
        expect_go=false
        continue
    fi
    case "$arg" in
        --help|-h) usage; exit 0 ;;
        --go) expect_go=true ;;
        --go=*) go_tool=${arg#--go=} ;;
    esac
done
if [ "$expect_go" = true ]; then
    echo '参数错误：--go 需要指定编译器路径。' >&2
    echo '退出码：2（参数错误）' >&2
    exit 2
fi
if ! go_path=$(command -v "$go_tool"); then
    echo "无法启动：找不到 Go 编译器 $go_tool；本工具无需 Python。" >&2
    echo '退出码：2（启动失败）' >&2
    exit 2
fi
case "$go_path" in /*) ;; *) go_path=$PWD/$go_path ;; esac

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
project_root=$(CDPATH= cd -- "$script_dir/../../.." && pwd -P)
if ! build_dir=$(mktemp -d /tmp/vhcu-verify-runner.XXXXXXXX); then
    echo '无法创建临时编译目录。' >&2
    echo '退出码：2（启动失败）' >&2
    exit 2
fi
runner_pid=
cleanup() { rm -rf -- "$build_dir"; }
stop_runner() {
    trap '' INT TERM
    task_pid=${runner_pid:-$!}
    if [ -n "$task_pid" ]; then
        kill -TERM "$task_pid" 2>/dev/null || :
        wait "$task_pid" 2>/dev/null || :
    fi
    echo '入口已中断，退出码：130（测试中断）' >&2
    exit 130
}
trap cleanup EXIT
trap stop_runner INT TERM
export VHCU_VERIFY_ROOT=$project_root
export VHCU_VERIFY_HOME=$script_dir
if [ -z "${GOCACHE:-}" ]; then
    GOCACHE=${TMPDIR:-/tmp}/vhcu-verify-go-cache-$(id -u)
    export GOCACHE
fi

# Compile the coordinator from source each run; it only imports the Go stdlib.
if ! (cd "$project_root" && CGO_ENABLED=0 \
    "$go_path" build -buildvcs=false -o "$build_dir/runner" ./samples/tests/vhcu/runner); then
    echo '无法启动：自测调度程序编译失败。' >&2
    echo '退出码：2（启动失败）' >&2
    exit 2
fi
"$build_dir/runner" "$@" &
runner_pid=$!
result=0
wait "$runner_pid" || result=$?
exit "$result"
