import unittest

from objective_probe import visible_cgroups


class CgroupMappingTests(unittest.TestCase):
    def test_v1_container_mount_root_maps_to_visible_leaf(self):
        membership = "7:cpu,cpuacct:/kubepods/pod123/container456\n"
        mounts = "1 0 0:1 /kubepods/pod123/container456 /sys/fs/cgroup/cpu,cpuacct ro - cgroup cgroup rw,cpu,cpuacct"
        paths = []
        rows = visible_cgroups(membership, mounts, lambda path: paths.append(str(path)) or "200000")
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["version"], 1)
        self.assertEqual(rows[0]["path"], "/sys/fs/cgroup/cpu,cpuacct")
        self.assertIn("/sys/fs/cgroup/cpu,cpuacct/cpu.cfs_quota_us", paths)

    def test_v2_reads_visible_ancestors_without_escaping_mount(self):
        rows = visible_cgroups("0::/user.slice/job.scope", "1 0 0:1 / /sys/fs/cgroup rw - cgroup2 cgroup rw", lambda _: None)
        self.assertEqual([row["path"] for row in rows],
                         ["/sys/fs/cgroup/user.slice/job.scope", "/sys/fs/cgroup/user.slice", "/sys/fs/cgroup"])
        self.assertTrue(all(row["memory.max"] is None for row in rows))

    def test_incompatible_membership_does_not_invent_a_path(self):
        rows = visible_cgroups("0::/elsewhere", "1 0 0:1 /hidden /sys/fs/cgroup ro - cgroup2 cgroup rw", lambda _: self.fail("unexpected read"))
        self.assertEqual(rows[0]["mapping"], "UNKNOWN")
        self.assertNotIn("path", rows[0])


if __name__ == "__main__":
    unittest.main()
