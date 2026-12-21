/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License"); you may not use this file except
 * in compliance with the License. You may obtain a copy of the License at
 * http://opensource.org/licenses/MIT
 * Unless required by applicable law or agreed to in writing, software distributed under
 * the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
 * either express or implied. See the License for the specific language governing permissions and
 * limitations under the License.
 */

package conflicthandler

type protocolConflict func([]string, []string) bool

// portSegment [start,end)
type portSegment struct {
	Start     int
	End       int
	Protocols []string
}

// return true if conflict
func (ps *portSegment) isConflictWithPort(compare protocolConflict, p portStruct) bool {
	if p.val >= ps.Start && p.val < ps.End {
		if compare(ps.Protocols, p.Protocols) {
			return true
		}
	}

	return false
}

// return true if conflict
func (ps *portSegment) isConflictWithPortSeg(compare protocolConflict, newPs portSegment) bool {
	if max(ps.Start, newPs.Start) < min(ps.End, newPs.End) {
		if compare(ps.Protocols, newPs.Protocols) {
			return true
		}
	}

	return false
}

type portStruct struct {
	val       int
	Protocols []string
}

// return true if conflict
func (p *portStruct) isConflictWithPort(compare protocolConflict, newPort portStruct) bool {
	if p.val == newPort.val {
		if compare(p.Protocols, newPort.Protocols) {
			return true
		}
	}

	return false
}

// return true if conflict
func (p *portStruct) isConflictWithPortSeg(compare protocolConflict, ps portSegment) bool {
	return ps.isConflictWithPort(compare, *p)
}

type resource struct {
	sharePort       func(string, string) bool
	usedPort        map[int]portStruct
	usedPortSegment []portSegment
}

func (h *ConflictHandler) newResource() *resource {
	res := &resource{
		usedPort:        make(map[int]portStruct),
		usedPortSegment: make([]portSegment, 0),
	}
	if sharing, ok := h.ingressConverter.GetValidater().(interface{ ProtocolsSharePort(string, string) bool }); ok {
		res.sharePort = sharing.ProtocolsSharePort
	}
	return res
}

// IsConflict return true if conflict with otherRes
func (r *resource) IsConflict(isTCPUDPReuse bool, otherRes *resource) bool {
	if otherRes == nil {
		return false
	}

	compare := func(first, second []string) bool {
		return isProtocolConflict(isTCPUDPReuse, first, second)
	}
	sharePort := r.sharePort
	if sharePort == nil {
		sharePort = otherRes.sharePort
	}
	if sharePort != nil {
		compare = func(first, second []string) bool { return claimedPortConflict(first, second, sharePort) }
	}
	return r.overlaps(otherRes, compare)
}

func (r *resource) overlaps(otherRes *resource, compare protocolConflict) bool {
	for portVal, port := range r.usedPort {
		if otherPort, ok := otherRes.usedPort[portVal]; ok {
			if port.isConflictWithPort(compare, otherPort) {
				return true
			}
		}

		for _, otherPortSeg := range otherRes.usedPortSegment {
			if port.isConflictWithPortSeg(compare, otherPortSeg) {
				return true
			}
		}
	}
	return r.segmentsOverlap(otherRes, compare)
}

func (r *resource) segmentsOverlap(otherRes *resource, compare protocolConflict) bool {
	for _, portSeg := range r.usedPortSegment {
		for _, port := range otherRes.usedPort {
			if portSeg.isConflictWithPort(compare, port) {
				return true
			}
		}

		for _, otherPortSeg := range otherRes.usedPortSegment {
			if portSeg.isConflictWithPortSeg(compare, otherPortSeg) {
				return true
			}
		}
	}

	return false
}

func claimedPortConflict(first, second []string, sharePort func(string, string) bool) bool {
	for _, a := range first {
		for _, b := range second {
			if !sharePort(a, b) {
				return true
			}
		}
	}
	return false
}

func (r *resource) addPort(port int, protocol string) {
	r.usedPort[port] = portStruct{val: port, Protocols: append(r.usedPort[port].Protocols, protocol)}
}
