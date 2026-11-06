import copy
import importlib.util
import json
from pathlib import Path
import unittest
ROOT=Path(__file__).resolve().parents[2]
spec=importlib.util.spec_from_file_location("compare",ROOT/"scripts/compare-work-experiments.py")
m=importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
class Experiments(unittest.TestCase):
 def setUp(self):
  root=ROOT/"docs/system/examples/work-measurement/experiment-example"
  self.p=json.loads((root/"plan.json").read_text()); self.t=json.loads((root/"trials.json").read_text())
 def test_denominators_failure_cost_and_unknown_price(self):
  r=m.report(self.p,self.t)
  self.assertEqual(r["arms"]["candidate"]["cohort_trials"],2)
  self.assertEqual(r["arms"]["candidate"]["unscored_or_incomplete"],2)
  self.assertIsNone(r["arms"]["candidate"]["recorded_tokens_per_accepted"])
  self.assertEqual(r["recorded_resource_total"],105)
  self.assertEqual(r["resource_overrun"],5)
  self.assertEqual(r["matched_comparisons"],0)
  self.assertEqual(r["arms"]["baseline"]["usage"]["api_equivalent_usd"]["known_trials"],0)
 def test_duplicate_conflict_and_late_result(self):
  self.assertEqual(len(m.import_trials(self.p,self.t+self.t)),3)
  changed=copy.deepcopy(self.t[0]);changed["tokens"]=999
  with self.assertRaises(ValueError):m.import_trials(self.p,self.t+[changed])
  late=copy.deepcopy(self.t[1]);late.update(repetition=2,trial_id="candidate2",status="completed",score=1)
  self.assertEqual(m.report(self.p,self.t+[late])["matched_comparisons"],1)
 def test_frozen_identity(self):
  for field in ("rubric_hash","case_hash","config_hash","plan_hash"):
   t=copy.deepcopy(self.t);t[0][field]="changed"
   with self.assertRaises(ValueError):m.report(self.p,t)
 def test_one_factor_and_limits(self):
  self.p["configurations"]["candidate"]["skills"]="changed"
  with self.assertRaises(ValueError):m.validate_plan(self.p)
  self.setUp();self.p.pop("total_seconds")
  with self.assertRaises(ValueError):m.validate_plan(self.p)
  self.setUp();self.p["resource_ceiling"]={"unit":"api_equivalent_usd","amount":5}
  with self.assertRaises(ValueError):m.validate_plan(self.p)
 def test_28_of_29(self):
  self.p["cases"]=[{"id":str(n),"hash":"fixed"} for n in range(29)];self.p.update(repetitions=1,trial_limit=58)
  ts=[]
  for n in range(28):
   t=copy.deepcopy(self.t[0]);t.update(case_id=str(n),case_hash="fixed",plan_hash=m.identity(self.p),trial_id=str(n));ts.append(t)
  r=m.report(self.p,ts);self.assertEqual(r["arms"]["baseline"]["completed_scored"],28)
  self.assertAlmostEqual(r["arms"]["baseline"]["score_sum_over_frozen_cohort"],28/29)
if __name__=="__main__":unittest.main()
