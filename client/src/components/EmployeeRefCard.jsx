import EmployeePhoto from './EmployeePhoto';

/**
 * The employee a request is about, with a photo big enough to recognise them:
 * shown in approval dialogs and under the employee field of request forms.
 * `employee` needs full_name / employee_code and, when known, face_photo_path /
 * photo_path (the shapes returned by the employee list, GET /api/hr/requests
 * and the kasbon list all fit).
 */
export default function EmployeeRefCard({ employee, extra, size = 72, style }) {
  if (!employee) return null;
  const name = employee.full_name || employee.employee_name;
  return (
    <div style={{
      display: 'flex', gap: '0.75rem', alignItems: 'center', padding: '0.6rem',
      background: '#f5f7fb', borderRadius: 10, margin: '0.5rem 0 0.75rem', ...style,
    }}>
      <EmployeePhoto name={name} facePhotoPath={employee.face_photo_path || employee.employee_face_photo_path}
        photoPath={employee.photo_path || employee.employee_photo_path} width={size} height={size} />
      <div style={{ minWidth: 0 }}>
        <div style={{ fontWeight: 600, color: '#223' }}>{name}</div>
        {employee.employee_code && <div style={{ fontSize: '0.8rem', color: '#778' }}>{employee.employee_code}</div>}
        {extra && <div style={{ fontSize: '0.8rem', color: '#556', marginTop: 2 }}>{extra}</div>}
      </div>
    </div>
  );
}
