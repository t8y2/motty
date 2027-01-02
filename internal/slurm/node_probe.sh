#!/usr/bin/env bash
# Read the same kernel files as the Python collector. No temporary files.
export LC_ALL=C
root=/sys/fs/cgroup
proc=/proc
host=$(hostname)
shopt -s nullglob globstar

emit() { printf '%s\0%s\0' "$1" "$2"; }
file() {
    local value=
    if [[ -r $2 ]]; then value=$(<"$2"); fi
    emit "$1" "$value"
}

snapshot() {
    local job=$1 want_gpu=$2 mem cpu base step list pid counter= count=0 unified=
    local rel="uid_$UID/job_$job"
    for base in slurm "slurm_${host%%.*}"; do
        mem="$root/memory/$base/$rel"
        if [[ -d $mem ]]; then
            cpu="$root/cpuacct/$base/$rel"
            [[ -d $cpu ]] || cpu="$root/cpu,cpuacct/$base/$rel"
            break
        fi
    done
    if [[ ! -d $mem ]]; then
        unified=1
        for mem in "$root/system.slice/slurmstepd.scope/job_$job" "$root"/system.slice/*_slurmstepd.scope/"job_$job" \
                   "$root/slurmstepd.scope/job_$job" "$root/slurm/$rel"; do
            [[ -d $mem ]] && break
        done
        [[ -d $mem ]] || return
    fi
    emit job "$job"
    emit group "$(stat -c %i "$mem")"
    file time "$proc/uptime"
    file memory.stat "$mem/memory.stat"
    if [[ $unified ]]; then
        file memory.current "$mem/memory.current"
        if [[ -r $mem/cpu.stat ]]; then counter=$(<"$mem/cpu.stat"); fi
        emit cpu.stat "$counter"
    else
        file memory.use_hierarchy "$mem/memory.use_hierarchy"
        file memory.usage_in_bytes "$mem/memory.usage_in_bytes"
        if [[ -r $cpu/cpuacct.usage ]]; then counter=$(<"$cpu/cpuacct.usage"); fi
        emit cpuacct.usage "$counter"
        for step in "$mem"/step_*; do
            if [[ ! -d $cpu/${step##*/} ]]; then
                emit missing.cpuacct "${step##*/}"
                counter=
                break
            fi
        done
    fi
    [[ $counter && ! $want_gpu ]] && return
    for list in "$mem"/**/cgroup.procs; do
        [[ -r $list ]] || continue
        local pids
        pids=$(<"$list")
        emit pids "$pids"
        if [[ ! $counter ]]; then
            for pid in $pids; do
                (( ++count > 4096 )) && { emit overflow 1; return; }
                [[ $pid =~ ^[0-9]+$ ]] && file stat "$proc/$pid/stat"
            done
        fi
    done
}

collect() {
    local initial= gpu= step= arg job info
    local -a jobs=()
    for arg in "$@"; do
        case "$arg" in
            --initial) initial=1 ;;
            --gpu) gpu=1 ;;
            --step) step=1 ;;
            *) [[ $arg =~ ^[0-9]+$ ]] && jobs+=("$arg") ;;
        esac
    done
    emit host "$host"
    emit hz "$(getconf CLK_TCK)"
    file self "$proc/self/cgroup"
    emit env "$SLURM_JOB_ID"
    if [[ $initial ]]; then
        for job in "${jobs[@]}"; do snapshot "$job" ""; done
        emit next ""
        sleep 1
    fi
    for job in "${jobs[@]}"; do snapshot "$job" "$gpu"; done
    if [[ $gpu ]]; then
        if [[ ! $step && $SLURM_JOB_ID =~ ^[0-9]+$ ]]; then
            emit allocation "$(timeout -k 1 3 scontrol -d -o show job "$SLURM_JOB_ID" || :)"
        fi
        for info in "$proc"/driver/nvidia/gpus/*/information; do file pci "$info"; done
        local fields=index,pci.bus_id,mig.mode.current,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw,name
        emit smi "$(timeout -k 1 3 nvidia-smi --query-gpu="$fields" --format=csv,noheader,nounits || :)"
        emit pmon "$(timeout -k 1 3 nvidia-smi pmon -s um -c 1 || :)"
    fi
    emit end ""
}

if [[ $1 == --gpu-step ]]; then
    first=1
    while IFS=' ' read -r -t 360 -a args; do
        [[ ${args[*]} == sample && $SLURM_JOB_ID == "$2" ]] || exit 1
        args=(--step "$2")
        [[ $first ]] && args+=(--initial)
        [[ $3 != - ]] && args+=(--gpu)
        first=
        timeout -k 2 20 bash --noprofile --norc -c "$BASH_EXECUTION_STRING" motty "${args[@]}" </dev/null || exit 1
    done
else
    collect "$@" 2>/dev/null | base64 -w0
    printf '\n'
fi
