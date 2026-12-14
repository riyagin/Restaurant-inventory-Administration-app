import { useState } from 'react';
import { uploadUrl } from '../api';

/**
 * A large employee photo for checking who a request is about (approval cards,
 * decision dialogs, request forms). Same source order as PersonAvatar: the
 * latest attendance-device face photo, then the HR photo, then the first
 * letter of the name. Fills the box it is given (object-fit: cover).
 */
export default function EmployeePhoto({ name, facePhotoPath, photoPath, width = 96, height = 96, radius = 12, style, className }) {
  const path = facePhotoPath || photoPath;
  const [failedPath, setFailedPath] = useState(null);
  const box = {
    width, height, minWidth: typeof width === 'number' ? width : undefined,
    borderRadius: radius, overflow: 'hidden', background: '#eef1f6', flexShrink: 0, ...style,
  };
  if (path && failedPath !== path) {
    return (
      <img src={uploadUrl(path)} alt={name ? `Foto ${name}` : 'Foto karyawan'} title={name || ''}
        onError={() => setFailedPath(path)} className={className}
        style={{ ...box, objectFit: 'cover', display: 'block' }} />
    );
  }
  const fontSize = typeof height === 'number' ? Math.round(height * 0.42) : '4rem';
  return (
    <div title={name || ''} role="img" aria-label={name ? `${name} (belum ada foto)` : 'Belum ada foto'} className={className} style={{
      ...box, color: '#8a93a6', display: 'flex', alignItems: 'center', justifyContent: 'center',
      fontSize, fontWeight: 600,
    }}>
      {(name || '?').charAt(0).toUpperCase()}
    </div>
  );
}
