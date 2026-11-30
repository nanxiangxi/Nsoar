import NsoarVer.Core.ArrFnCall
import NsoarVer.Core.StrFnSteps
import NsoarVer.Core.ArrFnSoundness
import NsoarVer.Core.FnBaseSoundness
import NsoarVer.Core.FnSoundness
import NsoarVer.Core.OwnFnCall
import NsoarVer.Core.Theorems
import NsoarVer.Proofs.EndToEnd
import NsoarVer.Proofs.X64Refinement
import NsoarVer.Backend.FnLIR
import NsoarVer.Backend.FnX64
import NsoarVer.Backend.OwnLIR
import NsoarVer.Backend.OwnFnX64
#print axioms NsoarVer.Core.check_sound
#print axioms NsoarVer.Core.check_no_err
#print axioms NsoarVer.Core.check_no_leak
#print axioms NsoarVer.Backend.compile_safe
#print axioms NsoarVer.Backend.lowerAI_correct
#print axioms NsoarVer.Backend.lowerProg_correct
#print axioms NsoarVer.Backend.x64_safe
#print axioms NsoarVer.CoreFn.base_safe_all
#print axioms NsoarVer.CoreFn.exec_safe_fn
#print axioms NsoarVer.CoreFn.run_safe_fn
#print axioms NsoarVer.CoreFn.evalArgs_sound
#print axioms NsoarVer.CoreFn.base_low_all
#print axioms NsoarVer.CoreFn.FnWF.callRestore
#print axioms NsoarVer.CoreFn.runBody_safe
#print axioms NsoarVer.CoreFn.checkModule_sound
#print axioms NsoarVer.CoreFn.checkModule_ret_no_leak
#print axioms NsoarVer.Backend.runFL_sim
#print axioms NsoarVer.Backend.runFLModule_ret
#print axioms NsoarVer.Backend.runFLModule_timeout
#print axioms NsoarVer.Backend.runFLModule_no_err
#print axioms NsoarVer.Backend.runFLModule_no_leak
#print axioms NsoarVer.Backend.compileModule_correct
#print axioms NsoarVer.Backend.compileModule_safe
#print axioms NsoarVer.Backend.runFX_sim
#print axioms NsoarVer.Backend.s_sim
#print axioms NsoarVer.Backend.r_sim
#print axioms NsoarVer.Backend.body_sim_all
#print axioms NsoarVer.Backend.runFXModule_ret
#print axioms NsoarVer.Backend.runFXModule_timeout
#print axioms NsoarVer.Backend.runFXModule_no_err
#print axioms NsoarVer.Backend.runFXModule_no_leak
#print axioms NsoarVer.Backend.compileFL_correct
#print axioms NsoarVer.Backend.compileFL_safe

#print axioms NsoarVer.CoreOwn.calleeEntryO
#print axioms NsoarVer.CoreOwn.callerRestoreOwned
#print axioms NsoarVer.CoreOwn.callerRestoreScalar
#print axioms NsoarVer.CoreOwn.runBodyO_safe
#print axioms NsoarVer.CoreOwn.checkModuleO_sound
#print axioms NsoarVer.CoreOwn.checkModuleO_ret_no_leak

#print axioms NsoarVer.Backend.runBodyO_erase
#print axioms NsoarVer.Backend.runFLModule_compileO_ret
#print axioms NsoarVer.Backend.runFLModule_compileO_no_err
#print axioms NsoarVer.Backend.compileO_correct
#print axioms NsoarVer.Backend.compileO_safe

#print axioms NsoarVer.Backend.runBodyO_FX
#print axioms NsoarVer.Backend.runFXModule_ret_of_runBodyO
#print axioms NsoarVer.Backend.runFXModule_timeout_of_runBodyO
#print axioms NsoarVer.Backend.runFXModule_compileO_no_err
#print axioms NsoarVer.Backend.runFXModule_compileO_no_leak
#print axioms NsoarVer.Backend.compileOFX_correct
#print axioms NsoarVer.Backend.compileOFX_safe
#print axioms NsoarVer.CoreArr.stepA_safe
#print axioms NsoarVer.CoreArr.runProgA_safe
#print axioms NsoarVer.CoreArr.checkModuleA_sound
#print axioms NsoarVer.CoreStr.stepS_safe
#print axioms NsoarVer.CoreArr.runProgAC_safe
#print axioms NsoarVer.CoreArr.checkModuleAC_sound
#print axioms NsoarVer.CoreStr.stepS_safe
#print axioms NsoarVer.CoreStr.runProgS_safe
#print axioms NsoarVer.CoreStr.checkModuleS_sound
