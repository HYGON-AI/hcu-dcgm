/* Copyright (c) 2026 Hygon Information Technology Co., Ltd.
 * SPDX-License-Identifier: Apache-2.0
 * Independent calls against the project's declared C ABI. */
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <inttypes.h>
#include <dmi_virtual.h>
#include <dmi_error.h>
#include <rocm_smi.h>

static void quote(const char *s) {
    putchar('"');
    for (const unsigned char *p = (const unsigned char *)(s ? s : ""); *p; ++p) {
        if (*p == '"' || *p == '\\') printf("\\%c", *p);
        else if (*p < 32) printf("\\u%04x", *p);
        else putchar(*p);
    }
    putchar('"');
}

static int failure(int code, bool rsmi) {
    const char *message = "unknown status";
    if (rsmi) rsmi_status_string((rsmi_status_t)code, &message);
    else dmiGetStatusString((dmiStatus)code, &message);
    printf("VHCU_JSON:{\"ok\":false,\"code\":%d,\"error\":", code);
    quote(message);
    puts(",\"data\":null}");
    return 1;
}

int main(int argc, char **argv) {
    if (argc < 2) return 2;
    const char *op = argv[1];
    int id = argc > 2 ? atoi(argv[2]) : 0;
    int cus = argc > 3 ? atoi(argv[3]) : 0;
    int mem = argc > 4 ? atoi(argv[4]) : 0;
    dmiStatus ret = DMI_STATUS_SUCCESS;
    dmiDeviceInfo info = {0};
    size_t remaining_cus = 0, remaining_memory = 0;
    int count = 0, busy = 0;
    bool enabled = false;

    if (!strcmp(op, "rsmi_count") || !strcmp(op, "bdf")) {
        rsmi_status_t status = rsmi_init(0);
        if (status != RSMI_STATUS_SUCCESS) return failure(status, true);
        uint32_t devices = 0;
        uint64_t bdf = 0;
        status = !strcmp(op, "bdf") ? rsmi_dev_pci_id_get((uint32_t)id, &bdf) : rsmi_num_monitor_devices(&devices);
        rsmi_status_t shutdown = rsmi_shut_down();
        if (status != RSMI_STATUS_SUCCESS) return failure(status, true);
        if (shutdown != RSMI_STATUS_SUCCESS) return failure(shutdown, true);
        printf("VHCU_JSON:{\"ok\":true,\"code\":0,\"data\":{");
        if (!strcmp(op, "bdf")) printf("\"bdf\":\"%04" PRIx64 ":%02" PRIx64 ":%02" PRIx64 ".%" PRIx64 "\"", bdf >> 32, (bdf >> 8) & 255, (bdf >> 3) & 31, bdf & 7);
        else printf("\"count\":%u", devices);
        puts("}}");
        return 0;
    }

    if (!strcmp(op, "count")) ret = dmiGetDeviceCount(&count);
    else if (!strcmp(op, "vcount")) ret = dmiGetVDeviceCount(&count);
    else if (!strcmp(op, "max")) ret = dmiGetMaxVDeviceCount(&count);
    else if (!strcmp(op, "pinfo")) ret = dmiGetDeviceInfo(id, &info);
    else if (!strcmp(op, "vinfo")) ret = dmiGetVDeviceInfo(id, &info);
    else if (!strcmp(op, "remaining")) ret = dmiGetDeviceRemainingInfo(id, &remaining_cus, &remaining_memory);
    else if (!strcmp(op, "pbusy")) ret = dmiGetDevBusyPercent(id, &busy);
    else if (!strcmp(op, "vbusy")) ret = dmiGetVDevBusyPercent(id, &busy);
    else if (!strcmp(op, "encryption")) ret = dmiGetEncryptionVMStatus(&enabled);
    else if (!strcmp(op, "encrypt")) ret = dmiSetEncryptionVMStatus(id != 0);
    else if (!strcmp(op, "create")) ret = dmiCreateVDevices(id, 1, &cus, &mem);
    else if (!strcmp(op, "update")) ret = dmiUpdateSingleVDevice(id, cus, mem);
    else if (!strcmp(op, "destroy")) ret = dmiDestroySingleVDevice(id);
    else if (!strcmp(op, "destroy_all")) ret = dmiDestroyVDevices(id);
    else if (!strcmp(op, "cycle")) {
        ret = dmiStartVDevice(id);
        if (ret != DMI_STATUS_SUCCESS) return failure(ret, false);
        ret = dmiStopVDevice(id); /* Same process, as required by the C contract. */
    } else {
        fputs("unknown operation\n", stderr);
        return 2;
    }
    if (ret != DMI_STATUS_SUCCESS) return failure(ret, false);
    fputs("VHCU_JSON:{\"ok\":true,\"code\":0,\"data\":{", stdout);
    if (!strcmp(op, "count") || !strcmp(op, "vcount") || !strcmp(op, "max")) printf("\"count\":%d", count);
    else if (!strcmp(op, "pinfo") || !strcmp(op, "vinfo")) {
        printf("\"id\":%d,\"physical_id\":%d,\"cus\":%d,\"memory_total\":%zu,\"memory_used\":%zu,\"container_id\":%" PRIu64 ",\"name\":", id, info.device_id, info.compute_unit_count, info.global_mem_size, info.usage_mem_size, info.container_id);
        info.name[DMI_NAME_SIZE - 1] = '\0';
        quote(info.name);
    } else if (!strcmp(op, "remaining")) printf("\"remaining_cus\":%zu,\"remaining_memory\":%zu", remaining_cus, remaining_memory);
    else if (!strcmp(op, "pbusy") || !strcmp(op, "vbusy")) printf("\"busy\":%d", busy);
    else if (!strcmp(op, "encryption")) printf("\"enabled\":%s", enabled ? "true" : "false");
    puts("}}");
    return 0;
}
