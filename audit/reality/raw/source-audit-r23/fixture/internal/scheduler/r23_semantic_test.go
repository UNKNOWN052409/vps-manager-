package scheduler
import ("math";"runtime";"sync";"testing")
func TestR23ScoreFiniteInputsTraceControl(t *testing.T) {
 s:=NewScorer();for i:=0;i<=32;i++ {v:=float64(i)/32;n:=NodeSnapshot{ID:"n",Alive:true,CPUAvailable:v,RAMAvailable:v,DiskAvailable:v,ProviderScore:v,PredictedLoad:v}
  score,traces:=s.ScoreWithTrace(n);sum:=0.0;for _,trace:=range traces {sum+=trace.Score*trace.Weight}
  if math.IsNaN(score)||score<0||score>1||math.Abs(score-sum)>1e-12 {t.Fatalf("finite trace control failed: %g",score)}
 }
}
func TestR23ScoreRejectsNaNTelemetry(t *testing.T) {
 bad:=0;s:=NewScorer();for dim:=0;dim<8;dim++ {n:=NodeSnapshot{ID:"n",Alive:true};p:=math.NaN()
  switch dim {case 0:n.CPUAvailable=p;case 1:n.RAMAvailable=p;case 2:n.DiskAvailable=p;case 3:n.LatencyMs=p;case 4:n.BandwidthMbps=p;case 5:n.ProviderScore=p;case 6:n.CostPerHour=p;case 7:n.PredictedLoad=p}
  if math.IsNaN(s.Score(n)){bad++}
 };if bad!=0 {t.Fatalf("R23_NAN_SCORE_PROPAGATION: %d/8 dimensions produce NaN",bad)}
}
func TestR23ScoreReliabilityLowerBound(t *testing.T) {
 bad:=0;for _,uptime:=range []float64{-24,-48,-240} {s:=NewScorer();s.RecordObservation("n",true,uptime);if s.ReliabilityScore("n")<0 {bad++}}
 if bad!=0 {t.Fatalf("R23_NEGATIVE_RELIABILITY: %d/3 negative-uptime inputs return negative score",bad)}
}
func TestR23ScoreWeightNormalization(t *testing.T) {
 s:=NewScorer();s.SetWeights(ScoreWeights{CPU:2});score:=s.Score(NodeSnapshot{ID:"n",Alive:true,CPUAvailable:1})
 if score<0||score>1 {t.Fatalf("R23_WEIGHT_RANGE: score=%g for accepted finite weights",score)}
}
func TestR23TopNNegativeDoesNotPanic(t *testing.T) {
 defer func(){if r:=recover();r!=nil {t.Fatalf("R23_NEGATIVE_TOPN_PANIC: %v",r)}}()
 NewScorer().TopN([]NodeSnapshot{{ID:"n",Alive:true}},-1)
}
func TestR23WeightsConcurrentNoRace(t *testing.T) {
 s:=NewScorer();var wg sync.WaitGroup;start:=make(chan struct{});wg.Add(2)
 go func(){defer wg.Done();<-start;for i:=0;i<4000;i++ {s.SetWeights(ScoreWeights{CPU:float64(i%2)});runtime.Gosched()}}()
 go func(){defer wg.Done();<-start;for i:=0;i<4000;i++ {s.ScoreWithTrace(NodeSnapshot{ID:"n",Alive:true,CPUAvailable:1});runtime.Gosched()}}()
 close(start);wg.Wait()
}
