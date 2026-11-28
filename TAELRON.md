# Taelron fork

Taelron's fork of
[joshuagrisham/cluster-api-provider-libvirt](https://github.com/joshuagrisham/cluster-api-provider-libvirt).
Rancher's Cluster API creates the VMs of the Taelron Platform's clusters
through it, on the host's KVM.

What differs from upstream:

- **VM CPU in `host-passthrough` mode** (`internal/libvirtclient`). Without a
  `<cpu>` element QEMU gives the guest an x86-64-v1 CPU; openSUSE Leap Micro 6
  and SUSE Linux Micro 6 need x86-64-v2 and do not boot.
- **Domains autostart** (`internal/libvirtclient`): libvirt starts each VM
  again when it starts, so a cluster comes back after its host was stopped.
- **ACPI and APIC** (`internal/libvirtclient`): the domain has
  `<features><acpi/><apic/></features>`, so the guest sees a power button
  and `virsh shutdown` stops it cleanly. Without it the host's
  libvirt-guests could only wait, then the VM was killed at every host stop.
- **Image and release:** `ghcr.io/taelron/cluster-api-provider-libvirt`,
  built by `.github/workflows/release.yml` on a tag `v<upstream>-taelron.<n>`.
  The release carries `infrastructure-components.yaml`, with the image as
  `name:tag@digest` (Rancher Turtles refuses a fetched image without a tag),
  and `metadata.yaml`.
- **Checks on every pull request:** `.github/workflows/build.yml`.

Releasing: tag `main`, for example `v0.2.1-taelron.1`, and push the tag.
