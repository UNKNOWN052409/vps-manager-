import base64
import json
import unittest

from packet_worker import canonical_job_sha256, receipt_binding
from seal_source_jobs import seal_jobs


class SealSourceJobsTests(unittest.TestCase):
    def job(self):
        return {"id": "JOB-1", "cohort_id": "cohort", "attempt_id": "attempt-1",
                "commands": [{"argv": ["go", "test", "-json", "./..."], "min_tests": 1}]}

    def test_uses_worker_canonical_contract(self):
        original = self.job()
        sealed, tasks = seal_jobs([original], "a" * 64)
        self.assertNotIn("job_sha256", original)
        self.assertEqual(sealed[0]["job_sha256"], canonical_job_sha256(original))
        encoded = tasks.strip().split()[-1]
        self.assertEqual(json.loads(base64.b64decode(encoded)), sealed[0])
        self.assertEqual(receipt_binding(sealed[0])["binding_status"], "bound")

    def test_run_identity_is_not_part_of_contract_hash(self):
        a = self.job()
        b = self.job()
        b.update(cohort_id="different", attempt_id="attempt-2")
        self.assertEqual(seal_jobs([a], "a"*64)[0][0]["job_sha256"],
                         seal_jobs([b], "a"*64)[0][0]["job_sha256"])

    def test_changed_command_changes_contract_hash(self):
        a, b = self.job(), self.job()
        b["commands"][0]["argv"].append("-race")
        self.assertNotEqual(seal_jobs([a], "a"*64)[0][0]["job_sha256"],
                            seal_jobs([b], "a"*64)[0][0]["job_sha256"])

    def test_incorrect_supplied_hash_is_rejected(self):
        job = self.job(); job["job_sha256"] = "0"*64
        with self.assertRaises(ValueError): seal_jobs([job], "a"*64)

    def test_duplicate_ids_and_attempts_are_rejected(self):
        for key in ("id", "attempt_id"):
            a, b = self.job(), self.job()
            b.update(id="JOB-2", attempt_id="attempt-2")
            b[key] = a[key]
            with self.subTest(key=key), self.assertRaises(ValueError):
                seal_jobs([a, b], "a"*64)

    def test_unbound_unsafe_and_empty_inputs_reject(self):
        job = self.job(); del job["attempt_id"]
        for jobs, sha in (([job], "a"*64), ([], "a"*64), ([self.job()], "bad")):
            with self.subTest(jobs=jobs, sha=sha), self.assertRaises(ValueError):
                seal_jobs(jobs, sha)

    def test_vacuous_minimum_cannot_be_sealed(self):
        job = self.job(); job["commands"][0]["min_tests"] = 0
        with self.assertRaises(ValueError): seal_jobs([job], "a"*64)


if __name__ == "__main__":
    unittest.main()
