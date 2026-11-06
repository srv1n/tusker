import copy
import importlib.util
import json
from pathlib import Path
import unittest
ROOT=Path(__file__).resolve().parents[2]
spec=importlib.util.spec_from_file_location("curate",ROOT/"scripts/curate-work-benchmarks.py")
m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m)
class Benchmarks(unittest.TestCase):
 def setUp(self):
  self.root=ROOT/"docs/system/examples/work-measurement/benchmark-cases"
  self.case=json.loads((self.root/"feedback-public-routing.json").read_text())
 def test_distilled_and_suite(self):
  self.assertTrue(m.validate_case(self.case,self.root)["eligible"])
  self.assertEqual(m.validate_suite(self.root/"suite.json")["eligible_count"],1)
 def test_frozen_evaluator_stays_outside_go_source_formatters(self):
  entry=self.case["evaluation_files"][0]
  self.assertTrue(entry["path"].endswith(".go.txt"))
  self.assertEqual(m.digest(self.root/entry["path"]),entry["hash"])
 def test_paths_hash_and_leakage(self):
  for path in ("../outside","/absolute"):
   c=copy.deepcopy(self.case);c["candidate_files"][0]["path"]=path
   self.assertFalse(m.validate_case(c,self.root)["eligible"])
  self.case["candidate_files"][0]["hash"]="changed dirty patch"
  self.assertFalse(m.validate_case(self.case,self.root)["eligible"])
  self.setUp();self.case["candidate_files"]+=self.case["evaluation_files"]
  self.assertTrue(any("leakage" in x for x in m.validate_case(self.case,self.root)["reasons"]))
 def test_unavailable_base_service_acceptance(self):
  self.case.update(type="faithful",base_commit="0"*40)
  self.assertFalse(m.validate_case(self.case,self.root,ROOT)["eligible"])
  self.setUp();self.case["environment"]["services"]=[{"name":"private","available":False}]
  self.assertFalse(m.validate_case(self.case,self.root)["eligible"])
  self.setUp();self.case["acceptance"]={}
  self.assertFalse(m.validate_case(self.case,self.root)["eligible"])
 def test_documentation_exclusion_is_not_task_invalidity(self):
  self.case.update(task_class="documentation",acceptance={"procedure":"human review","reproducible":False})
  r=m.validate_case(self.case,self.root)
  self.assertFalse(r["eligible"]);self.assertTrue(any("valid work" in x for x in r["reasons"]))
if __name__=="__main__":unittest.main()
